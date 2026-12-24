package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bot-loop/deploy-check/run"
	"github.com/bot-loop/deploy-check/runrecord"
	"github.com/bot-loop/deploy-check/suspects"
)

// suspectAPI는 v1...v2에 PR #12(작성자 봇, 병합 login-merger)와 #9(작성자 login-author)가 있는 저장소다.
func suspectAPI(w http.ResponseWriter, r *http.Request) {
	pr := func(number int, login, kind string) string {
		return fmt.Sprintf(`[{"number":%d,"title":"::error::title-%d","merged_at":"2026-01-02T0%d:00:00Z",`+
			`"user":{"login":%q,"type":%q},"base":{"repo":{"full_name":"example/demo"}}}]`,
			number, number, number%10, login, kind)
	}
	switch strings.TrimPrefix(r.URL.Path, "/repos/example/demo") {
	case "/compare/v1...v2":
		_, _ = fmt.Fprint(w, `{"status":"ahead","total_commits":2,"commits":[{"sha":"c1"},{"sha":"c2"}]}`)
	case "/commits/c1/pulls":
		_, _ = fmt.Fprint(w, pr(9, "login-author", "User"))
	case "/commits/c2/pulls":
		_, _ = fmt.Fprint(w, pr(12, "login-robot", "Bot"))
	case "/pulls/12":
		_, _ = fmt.Fprint(w, `{"merged_by":{"login":"login-merger","type":"User"}}`)
	case "/pulls/9/files":
		_, _ = fmt.Fprint(w, `[{"filename":"internal/items/list.go"}]`)
	case "/pulls/12/files":
		_, _ = fmt.Fprint(w, `[]`)
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

type suspectsEnv struct {
	dir, out, result string
	env              map[string]string
	requests         int
}

// newSuspectsEnv는 v1이 통과하고 v2가 실패한 출력 폴더를 만든다.
func newSuspectsEnv(t *testing.T) *suspectsEnv {
	t.Helper()
	e := &suspectsEnv{dir: t.TempDir()}
	e.out, e.result = filepath.Join(e.dir, "out"), filepath.Join(e.dir, "out", "result.json")
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		e.requests++
		suspectAPI(w, r)
	}))
	t.Cleanup(gh.Close)
	e.env = map[string]string{"GITHUB_TOKEN": "t", "GITHUB_API_URL": gh.URL}
	for _, res := range []run.Result{
		{SchemaVersion: 1, Service: "demo", TargetVersion: "v1", Verdict: run.Pass, SuiteDigest: "sha256:0", ExpectedSource: "human"},
		{
			SchemaVersion: 1, Service: "demo", TargetVersion: "v2", Verdict: run.Fail, SuiteDigest: "sha256:0",
			ExpectedSource: "human", Files: []run.FileResult{{Name: "items.hurl", Verdict: run.Fail}},
		},
	} {
		err := save(e.out, runrecord.Run{
			BotVersion: "0.2.0", Trigger: "human", DataScope: "internal", TargetVersion: res.TargetVersion, Result: res,
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	return e
}

func (e *suspectsEnv) invoke(extra ...string) call {
	args := append([]string{
		"--result", e.result, "--repo", "example/demo", "--out", e.out,
		"--bot-version", "0.2.0", "--trigger", "human", "--data-scope", "internal",
	}, extra...)
	var stdout, stderr bytes.Buffer
	code := suspectsCommand(context.Background(), args, func(k string) string { return e.env[k] }, &stdout, &stderr)
	return call{code, stdout.String(), stderr.String()}
}

func (e *suspectsEnv) report(t *testing.T) suspects.Report {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(e.out, suspectsFile))
	if err != nil {
		t.Fatal(err)
	}
	var r suspects.Report
	if err := json.Unmarshal(data, &r); err != nil {
		t.Fatal(err)
	}
	return r
}

func lastSpan(t *testing.T, dir string) (string, map[string]any) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, "spans.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	line := lines[len(lines)-1]
	var span map[string]any
	if err := json.Unmarshal([]byte(line), &span); err != nil {
		t.Fatal(err)
	}
	return line, span
}

func TestSuspectsCommand(t *testing.T) {
	e := newSuspectsEnv(t)
	rules := filepath.Join(e.dir, "rules.yaml")
	data, err := os.ReadFile("../../deploy/targets.example.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(rules, data, 0o600); err != nil {
		t.Fatal(err)
	}
	got := e.invoke("--rules", rules)
	if got.code != 0 || !strings.Contains(got.stdout, "  | #9 ::error::title-9 [items.hurl]\n") ||
		strings.Contains(got.stdout, "\n::") {
		t.Fatalf("got = %+v", got)
	}
	r := e.report(t)
	// 겹치는 #9가 더 늦게 병합된 #12보다 앞선다.
	if len(r.PullRequests) != 2 || r.PullRequests[0].Number != 9 || r.From != "v1" || r.To != "v2" ||
		len(r.Recipients) != 2 || r.Recipients[1].Login != "login-merger" {
		t.Errorf("report = %+v", r)
	}
	_, span := lastSpan(t, e.out)
	for k, want := range map[string]any{
		"bot.deploy_check.kind": "suspects", "bot.deploy_check.suspect_prs": "#9,#12",
		"bot.deploy_check.suspect_count": float64(2), "bot.task_key": "demo@v2",
		"bot.expected_source": "rule", "bot.rule_version": ruleVersion(data), "bot.execution_status": "success",
	} {
		if span[k] != want {
			t.Errorf("%s = %v, want %v", k, span[k], want)
		}
	}
}

func TestSuspectsSpanOmitsLogins(t *testing.T) {
	e := newSuspectsEnv(t)
	if got := e.invoke(); got.code != 0 {
		t.Fatalf("got = %+v", got)
	}
	line, _ := lastSpan(t, e.out)
	for _, secret := range []string{"login-", "title-", "@login"} {
		if strings.Contains(line, secret) {
			t.Errorf("span에 %q가 있음: %s", secret, line)
		}
	}
}

func TestSuspectsCommandUndecidable(t *testing.T) {
	for name, tc := range map[string]struct {
		args   []string
		reason run.Reason
	}{
		"no_previous_pass": {[]string{"--spans", "none.jsonl"}, run.NoPreviousPass},
		"github_api":       {[]string{"--from", "v0"}, run.GitHubAPI},
	} {
		t.Run(name, func(t *testing.T) {
			e := newSuspectsEnv(t)
			got := e.invoke(tc.args...)
			if r := e.report(t); got.code != 3 || r.Reason != tc.reason || len(r.PullRequests) != 0 {
				t.Errorf("got = %+v, report = %+v", got, r)
			}
			_, span := lastSpan(t, e.out)
			if span["bot.deploy_check.reason"] != string(tc.reason) || span["bot.execution_status"] != "undecidable" {
				t.Errorf("span = %v", span)
			}
		})
	}
}

func assertDoc(t *testing.T, path, text string) {
	t.Helper()
	doc, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(doc), text) {
		t.Errorf("%s에 문구가 없음: %s", path, text)
	}
}

// 설계 문서 「#12 오류」 표와 README 이유 표의 종료 코드를 명령이 실제로 낸 값과 맞춘다.
func TestSuspectsRefInvalidExitCodeMatchesDocs(t *testing.T) {
	const (
		argumentDesign = "| `suspects` 명령의 `--from`, `--to`, `--to`가 없을 때 결과의 `target_version`이 커밋·태그 이름이 아님 | " +
			"`suspects.json`을 남기지 않고 종료 코드 %d |"
		argumentReadme = "`suspects` 명령의 `--from`, `--to`, `--to`가 없을 때 결과의 `target_version`이면 종료 코드 %d,"
	)
	digest := "sha256:" + strings.Repeat("a", 64)
	for name, tc := range map[string]struct {
		history        bool // 이전 통과 버전을 spans.jsonl에서 찾음
		args           []string
		code           int
		design, readme string
	}{
		"from": {false, []string{"--from", digest}, exitUsage, argumentDesign, argumentReadme},
		"to":   {false, []string{"--to", digest}, exitUsage, argumentDesign, argumentReadme},
		"history": {
			true, nil, exitUndecidable,
			"| `spans.jsonl`에서 찾은 이전 통과 버전이 커밋·태그 이름이 아님(다이제스트 등) | `suspects.json`에 `ref_invalid`, 종료 코드 %d |",
			"`spans.jsonl`에서 찾은 이전 통과 버전이면 `suspects.json`에 남기고 종료 코드 %d |",
		},
	} {
		t.Run(name, func(t *testing.T) {
			e := newSuspectsEnv(t)
			args := tc.args
			if tc.history {
				spans := filepath.Join(e.dir, "digest.jsonl")
				line := `{"bot.deploy_check.service":"demo","bot.deploy_check.verdict":"pass","bot.deploy_check.kind":"expect",` +
					`"bot.deploy_check.target_version":"` + digest + `"}`
				if err := os.WriteFile(spans, []byte(line+"\n"), 0o600); err != nil {
					t.Fatal(err)
				}
				args = []string{"--spans", spans}
			}
			got := e.invoke(args...)
			if got.code != tc.code || e.requests != 0 {
				t.Fatalf("got = %+v, requests = %d", got, e.requests)
			}
			if tc.history {
				if r := e.report(t); r.Reason != run.RefInvalid || r.From != digest {
					t.Errorf("report = %+v", r)
				}
			} else if _, err := os.Stat(filepath.Join(e.out, suspectsFile)); !os.IsNotExist(err) {
				t.Errorf("suspects.json: %v", err)
			}
			assertDoc(t, "../../docs/design/v0.2.md", fmt.Sprintf(tc.design, got.code))
			assertDoc(t, "../../README.md", fmt.Sprintf(tc.readme, got.code))
		})
	}

	// 결과의 target_version이 다이제스트여도 --to를 주면 그 값으로 계산한다.
	t.Run("result", func(t *testing.T) {
		e := newSuspectsEnv(t)
		body := `{"schema_version":1,"service":"demo","target_version":"` + digest + `","verdict":"fail"}`
		if err := os.WriteFile(e.result, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := e.invoke(); got.code != exitUsage || e.requests != 0 {
			t.Errorf("--to 없음: got = %+v, requests = %d", got, e.requests)
		}
		if _, err := os.Stat(filepath.Join(e.out, suspectsFile)); !os.IsNotExist(err) {
			t.Errorf("suspects.json: %v", err)
		}
		if got := e.invoke("--to", "v2"); got.code != exitPass {
			t.Fatalf("--to v2: got = %+v", got)
		}
		if r := e.report(t); r.TargetVersion != digest || r.To != "v2" || len(r.PullRequests) != 2 {
			t.Errorf("report = %+v", r)
		}
	})
}

func TestSuspectsCommandInputErrors(t *testing.T) {
	passed := filepath.Join(t.TempDir(), "passed.json")
	body := `{"schema_version":1,"service":"demo","target_version":"v2","verdict":"pass"}`
	if err := os.WriteFile(passed, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, edit := range map[string]func(*suspectsEnv) call{
		"passed_result":  func(e *suspectsEnv) call { return e.invoke("--result", passed) },
		"missing_result": func(e *suspectsEnv) call { return e.invoke("--result", passed+".none") },
		"no_result":      func(e *suspectsEnv) call { return e.invoke("--result", "") },
		"no_repo":        func(e *suspectsEnv) call { return e.invoke("--repo", "") },
		"bad_repo":       func(e *suspectsEnv) call { return e.invoke("--repo", "example/..") },
		"bad_from":       func(e *suspectsEnv) call { return e.invoke("--from", "v1...v2") },
		"bad_to":         func(e *suspectsEnv) call { return e.invoke("--to", "sha256:0") },
		"bad_rules":      func(e *suspectsEnv) call { return e.invoke("--rules", passed) },
		"bad_trigger":    func(e *suspectsEnv) call { return e.invoke("--trigger", "cron") },
		"argument":       func(e *suspectsEnv) call { return e.invoke("extra") },
		"no_token":       func(e *suspectsEnv) call { delete(e.env, "GITHUB_TOKEN"); return e.invoke() },
	} {
		t.Run(name, func(t *testing.T) {
			e := newSuspectsEnv(t)
			stale := filepath.Join(e.out, suspectsFile)
			if err := os.WriteFile(stale, []byte("{}"), 0o600); err != nil {
				t.Fatal(err)
			}
			got := edit(e)
			// 인자 파싱 뒤의 실패는 이전 결과를 남기지 않는다.
			if _, err := os.Stat(stale); got.code != 2 || e.requests != 0 || (name != "argument" && !os.IsNotExist(err)) {
				t.Errorf("got = %+v, requests = %d, stat = %v", got, e.requests, err)
			}
		})
	}
}

func TestSuspectsDispatch(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := dispatch(context.Background(), []string{"suspects", "--out", t.TempDir()}, &stdout, &stderr)
	if code != 2 || !strings.Contains(stderr.String(), "--result and --repo are required") {
		t.Errorf("code = %d, stderr = %s", code, stderr.String())
	}
}
