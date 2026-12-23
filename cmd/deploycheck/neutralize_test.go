package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"unicode"

	"github.com/bot-loop/deploy-check/deployverify"
	"github.com/bot-loop/deploy-check/isolate"
	"github.com/bot-loop/deploy-check/run"
	"github.com/bot-loop/deploy-check/suspects"
)

// commandText는 "##["와 줄바꿈 뒤 "::"가 든 문구다. 파일 이름으로도 쓴다.
const commandText = "x ##[error]a\n::error::b"

// checkNeutralized는 러너처럼 줄을 나눠 명령으로 읽힐 줄이 없는지, 두 문구가 바뀐 채 남았는지 본다.
func checkNeutralized(t *testing.T, stderr string) {
	t.Helper()
	for _, line := range regexp.MustCompile(`\r\n|\r|\n`).Split(stderr, -1) {
		if strings.Contains(line, "##[") || strings.HasPrefix(strings.TrimLeftFunc(line, unicode.IsSpace), "::") {
			t.Errorf("명령으로 읽히는 줄 %q\nstderr = %q", line, stderr)
		}
	}
	if !strings.Contains(stderr, "x ## [error]a\n: :error::b") {
		t.Errorf("오류 문구가 없음: stderr = %q", stderr)
	}
}

func TestNeutralize(t *testing.T) {
	for in, want := range map[string]string{
		"plain\ntext":             "plain\ntext",
		"a ##[error]b":            "a ## [error]b",
		"::error::a":              ": :error::a",
		"a\n::error::b":           "a\n: :error::b",
		"a\r::error::b":           "a\n: :error::b",
		"a\r\n::error::b":         "a\n: :error::b",
		"a\n\n::error::b":         "a\n\n: :error::b",
		"a\n \t::error::b":        "a\n \t: :error::b",
		"a\n\v\f::error::b":       "a\n\v\f: :error::b",
		"a\n\u0085\u00a0::b::":    "a\n\u0085\u00a0: :b::",
		"a\n\u2028\u3000::b::":    "a\n\u2028\u3000: :b::",
		"::a::\n::b::":            ": :a::\n: :b::",
		"std::string, [::1]:8080": "std::string, [::1]:8080",
	} {
		if got := neutralize(in); got != want {
			t.Errorf("neutralize(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestCommandsNeutralizeErrors(t *testing.T) {
	t.Setenv("KUBERNETES_SERVICE_HOST", "")
	missing := filepath.Join(t.TempDir(), commandText)
	file := filepath.Join(t.TempDir(), commandText)
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		code   int
		invoke func(t *testing.T) call
	}{
		"compare": {exitUsage, func(t *testing.T) call {
			code, stdout, stderr := runDispatch(compareArgs("http://127.0.0.1:1", "http://127.0.0.1:2", "http://127.0.0.1:3",
				missing, t.TempDir()))
			return call{code, stdout, stderr}
		}},
		"handle": {exitUsage, func(t *testing.T) call { return newHandleEnv(t).invoke("--task", missing) }},
		"isolated": {exitUsage, func(t *testing.T) call {
			return isolated(t, testEnv, isolatedArgs(t.TempDir(), "--suite", missing, "--", "demo")...)
		}},
		"job": {exitUsage, func(t *testing.T) call {
			return invokeJob(append(jobArgs(missing, t.TempDir()), "--context", "c")...)
		}},
		"lint": {exitUsage, func(*testing.T) call { return invokeLint("--root", missing) }},
		"mutate": {exitRecord, func(t *testing.T) call {
			var stdout, stderr bytes.Buffer
			code := measureCommand(context.Background(),
				[]string{"--suite", "s", "--out", filepath.Join(t.TempDir(), "doc.md"), "--note", "n"}, &stdout, &stderr,
				func(context.Context, run.Config) (run.Result, error) { return run.Result{}, errors.New(commandText) })
			return call{code, stdout.String(), stderr.String()}
		}},
		"notes": {exitUsage, func(t *testing.T) call { return newNotesEnv(t, run.Pass).invoke("--result", missing) }},
		"report": {exitRecord, func(*testing.T) call {
			code, stdout, stderr := runDispatch([]string{"report", "--out", file})
			return call{code, stdout, stderr}
		}},
		"run": {exitUsage, func(t *testing.T) call {
			return invoke(append(runArgs(fakeHurl(t, passReport, "0", ""), t.TempDir()), "--suite", missing)...)
		}},
		"summarize": {exitUsage, func(t *testing.T) call {
			return summarize(&notesEnv{}, "--notes", missing, "--request-out", filepath.Join(t.TempDir(), "request.json"))
		}},
		"suspects": {exitUsage, func(t *testing.T) call { return newSuspectsEnv(t).invoke("--result", missing) }},
	} {
		t.Run(name, func(t *testing.T) {
			got := tc.invoke(t)
			if got.code != tc.code {
				t.Errorf("code = %d, want %d", got.code, tc.code)
			}
			checkNeutralized(t, got.stderr)
		})
	}
}

// %q로 쓰는 값은 줄바꿈이 이스케이프되고 "##["만 남는다.
func TestCommandsNeutralizeQuotedValues(t *testing.T) {
	empty := filepath.Join(t.TempDir(), "##[error]x")
	if err := os.Mkdir(empty, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, got := range map[string]call{
		"db-sweep argument": sweep(t, testAdminURL, "##[error]x"),
		"lint argument":     invokeLint("##[error]x"),
		"lint empty root":   invokeLint("--root", empty),
	} {
		if got.code != exitUsage || !strings.Contains(got.stderr, "## [error]x") || strings.Contains(got.stderr, "##[") {
			t.Errorf("%s: %+v", name, got)
		}
	}
}

func TestIsolatedCommandNeutralizesCleanupError(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := isolateCommand(context.Background(), isolatedArgs(t.TempDir(), "--", "demo"),
		func(k string) string { return testEnv[k] }, &stdout, &stderr,
		func(context.Context, isolate.Config) (run.Result, error) {
			return run.Result{
				Service: "demo", Verdict: run.Pass, SuiteDigest: "sha256:0", ExpectedSource: "human", CleanupError: commandText,
			}, nil
		})
	if code != exitPass || !strings.Contains(stderr.String(), "db-sweep으로 지움") {
		t.Errorf("code = %d, stderr = %q", code, &stderr)
	}
	checkNeutralized(t, stderr.String())
}

// Job 생성 결과를 모르고 삭제도 거부되면 API 서버의 문구가 CleanupError에 들어간다.
func TestJobCommandNeutralizesCleanupError(t *testing.T) {
	t.Setenv("KUBERNETES_SERVICE_HOST", "")
	kubeconfig := kubeServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		code, message := http.StatusForbidden, commandText
		if r.Method == http.MethodPost {
			code, message = http.StatusInternalServerError, "unknown"
		}
		w.WriteHeader(code)
		if err := json.NewEncoder(w).Encode(map[string]any{
			"kind": "Status", "apiVersion": "v1", "status": "Failure", "message": message, "code": code,
		}); err != nil {
			t.Error(err)
		}
	})
	got := invokeJob(append(jobArgs(kubeconfig, t.TempDir()), "--context", "c")...)
	if got.code != exitUndecidable || !strings.Contains(got.stderr, "삭제 실패") {
		t.Errorf("%+v", got)
	}
	checkNeutralized(t, got.stderr)
}

func TestReportNeutralizesErrors(t *testing.T) {
	task := deployverify.Task{BotVersion: "0.2.0", Trigger: "bot", DataScope: "internal"}
	result := run.Result{Service: "demo", TargetVersion: "v2", Verdict: run.Pass, SuiteDigest: "sha256:0", ExpectedSource: "human"}
	cleanup := result
	cleanup.CleanupError = commandText
	// out 자리에 파일이 있으면 저장하지 못하고 오류에 경로가 들어간다.
	file := filepath.Join(t.TempDir(), commandText)
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		outcome deployverify.Outcome
		out     string
		code    int
	}{
		"cleanup":     {deployverify.Outcome{Results: []run.Result{cleanup}}, t.TempDir(), exitPass},
		"save result": {deployverify.Outcome{Results: []run.Result{result}}, file, exitRecord},
		"save suspects": {deployverify.Outcome{Suspects: []deployverify.Suspects{{
			Report: suspects.Report{Service: "demo", TargetVersion: "v2", Reason: run.GitHubAPI},
		}}}, file, exitRecord},
		"find suspects": {deployverify.Outcome{Suspects: []deployverify.Suspects{{
			Report: suspects.Report{Service: "demo", TargetVersion: "v2", Reason: run.GitHubAPI}, Err: errors.New(commandText),
		}}}, t.TempDir(), exitPass},
	} {
		t.Run(name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			if code := report(task, ruleVersion(nil), tc.outcome, tc.out, &stdout, &stderr); code != tc.code {
				t.Errorf("code = %d, want %d", code, tc.code)
			}
			checkNeutralized(t, stderr.String())
		})
	}
}
