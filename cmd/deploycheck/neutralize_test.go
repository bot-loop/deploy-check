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

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/bot-loop/deploy-check/deployverify"
	"github.com/bot-loop/deploy-check/internal/neutral/neutraltest"
	"github.com/bot-loop/deploy-check/isolate"
	"github.com/bot-loop/deploy-check/run"
	"github.com/bot-loop/deploy-check/runid"
	"github.com/bot-loop/deploy-check/suspects"
)

const commandText = neutraltest.CommandText

func checkNeutralized(t *testing.T, output string) {
	t.Helper()
	neutraltest.Check(t, output)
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

// 사용법에 적힌 하위 명령을 모두 돌려, 새 명령이 flag 오류를 그대로 쓰면 실패하게 한다.
func TestCommandsNeutralizeFlagErrors(t *testing.T) {
	names := map[string]bool{}
	for _, m := range regexp.MustCompile(`(?m)^(?:usage:)?\s+deploycheck (\S+)`).FindAllStringSubmatch(usage, -1) {
		names[m[1]] = true
	}
	if len(names) == 0 {
		t.Fatal("사용법에서 하위 명령을 읽지 못함")
	}
	for name := range names {
		for kind, arg := range map[string]string{
			"flag provided but not defined": "-" + commandText,
			"bad flag syntax":               "---" + commandText,
		} {
			t.Run(name+"/"+kind, func(t *testing.T) {
				// 해석이 실패해도 이전 출력을 지우는 명령이 있어 --out을 준다.
				code, stdout, stderr := runDispatch([]string{name, arg, "--out", t.TempDir()})
				if code != exitUsage || stdout != "" || !strings.HasPrefix(stderr, kind) {
					t.Errorf("code = %d, stdout = %q, stderr = %q", code, stdout, stderr)
				}
				checkNeutralized(t, stderr)
			})
		}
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
		"db-sweep value":    sweep(t, testAdminURL, "--older-than", "##[error]x"),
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

func TestPrintResultNeutralizesVerdictAndReason(t *testing.T) {
	const command, want = commandText, "x ## [error]a\n: :error::b"
	for name, tc := range map[string]struct {
		res  run.Result
		want string
	}{
		"file verdict": {
			run.Result{Verdict: run.Fail, Files: []run.FileResult{{Name: "a.hurl", Verdict: command}}},
			"verdict: fail\na.hurl: " + want + " (requests 0, asserts 0)\n",
		},
		"file reason": {
			run.Result{Verdict: run.Fail, Files: []run.FileResult{{Name: "a.hurl", Verdict: run.Undecidable, Reason: command}}},
			"verdict: fail\na.hurl: undecidable (" + want + ") (requests 0, asserts 0)\n",
		},
		"reason": {run.Result{Verdict: run.Undecidable, Reason: command}, "verdict: undecidable (" + want + ")\n"},
	} {
		t.Run(name, func(t *testing.T) {
			var out bytes.Buffer
			printResult(&out, tc.res)
			if got := out.String(); got != tc.want {
				t.Errorf("stdout = %q, want %q", got, tc.want)
			}
			checkNeutralized(t, out.String())
		})
	}
}

// Pod 로그의 결과 줄에 든 정해지지 않은 판정과 이유는 출력, result.json, span 어디에도 남지 않는다.
func TestJobCommandDropsForgedPodResult(t *testing.T) {
	t.Setenv("KUBERNETES_SERVICE_HOST", "")
	const jobs, pods = "/apis/batch/v1/namespaces/deploy-check/jobs", "/api/v1/namespaces/deploy-check/pods"
	kubeconfig := kubeServer(t, func(w http.ResponseWriter, r *http.Request) {
		var reply any
		switch {
		case r.Method == http.MethodPost, r.Method == http.MethodDelete:
			reply = metav1.Status{TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Status"}, Status: metav1.StatusSuccess}
		case strings.HasPrefix(r.URL.Path, jobs+"/dc-"):
			reply = batchv1.Job{
				TypeMeta: metav1.TypeMeta{APIVersion: "batch/v1", Kind: "Job"},
				Status:   batchv1.JobStatus{Conditions: []batchv1.JobCondition{{Type: batchv1.JobFailed, Status: corev1.ConditionTrue}}},
			}
		case r.URL.Path == pods:
			// Pod 이름을 Job 이름과 같게 두어 로그 요청의 경로에서 run_id를 읽는다.
			_, name, _ := strings.Cut(r.URL.Query().Get("labelSelector"), "=")
			reply = corev1.PodList{TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "PodList"}, Items: []corev1.Pod{{
				ObjectMeta: metav1.ObjectMeta{Name: name},
				Status: corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{{
					Name:  "deploycheck",
					State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: exitUndecidable}},
				}}},
			}}}
		case strings.HasPrefix(r.URL.Path, pods+"/dc-") && strings.HasSuffix(r.URL.Path, "/log"):
			id := runid.ID(strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, pods+"/dc-"), "/log"))
			if err := printResultLine(w, run.Result{
				SchemaVersion: 1, RunID: id, Service: "demo", Target: "http://demo.demo.svc:8080", TargetVersion: "v2",
				SuiteDigest: "sha256:0", ExpectedSource: "human", Verdict: run.Undecidable, Reason: commandText,
				Files: []run.FileResult{{Name: "a.hurl", Verdict: commandText, Reason: commandText}},
			}); err != nil {
				t.Error(err)
			}
			return
		default:
			t.Errorf("모르는 요청 %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(reply); err != nil {
			t.Error(err)
		}
	})
	out := t.TempDir()
	got := invokeJob(append(jobArgs(kubeconfig, out), "--context", "c")...)
	if got.code != exitUndecidable || got.stderr != "" || !strings.HasPrefix(got.stdout, "verdict: undecidable (job_result)\n") {
		t.Fatalf("%+v", got)
	}
	written := map[string]string{"stdout": got.stdout}
	for _, name := range []string{"result.json", "spans.jsonl"} {
		data, err := os.ReadFile(filepath.Join(out, name))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(data), string(run.JobResult)) {
			t.Errorf("%s에 job_result가 없음: %s", name, data)
		}
		written[name] = string(data)
	}
	for name, text := range written {
		if strings.Contains(text, "[error]") || strings.Contains(text, ":error::") {
			t.Errorf("%s에 Pod 로그의 값이 남음: %s", name, text)
		}
	}
}

// result.json은 이 프로세스가 쓴 것이 아닐 수 있다.
func TestReportCommandNeutralizesReason(t *testing.T) {
	out := t.TempDir()
	data, err := json.Marshal(run.Result{
		SchemaVersion: 1, Service: "demo", TargetVersion: "v2", Verdict: run.Undecidable, Reason: commandText,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(out, "result.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	code, stdout, stderr := runDispatch([]string{"report", "--out", out})
	if code != exitUndecidable || stderr != "" {
		t.Fatalf("code = %d, stderr = %q", code, stderr)
	}
	checkNeutralized(t, stdout)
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
