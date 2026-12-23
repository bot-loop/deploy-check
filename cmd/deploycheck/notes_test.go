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

	"github.com/bot-loop/deploy-check/notes"
	"github.com/bot-loop/deploy-check/run"
)

type notesEnv struct {
	dir, out, result string
	env              map[string]string
	requests         int
	api              http.HandlerFunc
}

// newNotesEnv는 suspectAPI의 저장소와 verdict로 끝난 v2의 결과를 만든다.
func newNotesEnv(t *testing.T, verdict run.Verdict) *notesEnv {
	t.Helper()
	e := &notesEnv{dir: t.TempDir(), api: suspectAPI}
	e.out, e.result = filepath.Join(e.dir, "out"), filepath.Join(e.dir, "result.json")
	body := fmt.Sprintf(`{"schema_version":1,"service":"demo","target_version":"v2","verdict":%q}`, verdict)
	if err := os.WriteFile(e.result, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		e.requests++
		e.api(w, r)
	}))
	t.Cleanup(gh.Close)
	e.env = map[string]string{"GITHUB_TOKEN": "t", "GITHUB_API_URL": gh.URL}
	return e
}

func (e *notesEnv) invoke(extra ...string) call {
	args := append([]string{
		"--repo", "example/demo", "--from", "v1", "--to", "v2", "--result", e.result,
		"--check-url", "https://example.com/runs/1", "--out", e.out,
		"--bot-version", "0.2.0", "--trigger", "human", "--data-scope", "internal",
	}, extra...)
	var stdout, stderr bytes.Buffer
	code := notesCommand(context.Background(), args, func(k string) string { return e.env[k] }, &stdout, &stderr)
	return call{code, stdout.String(), stderr.String()}
}

// outputs는 출력 폴더의 파일 이름이다. 임시 파일도 센다.
func (e *notesEnv) outputs(t *testing.T) string {
	t.Helper()
	entries, err := os.ReadDir(e.out)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	var names []string
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	return strings.Join(names, " ")
}

func TestNotesCommand(t *testing.T) {
	for _, verdict := range []run.Verdict{run.Pass, run.Fail, run.Undecidable} {
		t.Run(string(verdict), func(t *testing.T) {
			e := newNotesEnv(t, verdict)
			got := e.invoke()
			if got.code != 0 || got.stdout != "notes: 2 pull requests, 0 direct commits\n" {
				t.Fatalf("got = %+v", got)
			}
			if files := e.outputs(t); files != "notes.json notes.md spans.jsonl" {
				t.Fatalf("files = %q", files)
			}
			data, err := os.ReadFile(filepath.Join(e.out, notesFile))
			if err != nil {
				t.Fatal(err)
			}
			var n notes.Notes
			if err := json.Unmarshal(data, &n); err != nil {
				t.Fatal(err)
			}
			if n.Repository != "example/demo" || n.Check.Verdict != verdict || n.From != "v1" || n.To != "v2" ||
				len(n.Sections) != 1 || len(n.Sections[0].PullRequests) != 2 {
				t.Errorf("notes = %+v", n)
			}
			md, err := os.ReadFile(filepath.Join(e.out, markdownFile))
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(md), "([#9](https://github.com/example/demo/pull/9))") {
				t.Errorf("notes.md:\n%s", md)
			}
			line, span := lastSpan(t, e.out)
			for k, want := range map[string]any{
				"bot.deploy_check.kind": "notes", "bot.deploy_check.notes_count": float64(2),
				"bot.deploy_check.direct_commit_count": float64(0), "bot.task_key": "demo@v2",
				"bot.expected_source": "rule", "bot.rule_version": n.RulesDigest, "bot.execution_status": "success",
				"bot.deploy_check.verdict": nil,
			} {
				if span[k] != want {
					t.Errorf("%s = %v, want %v", k, span[k], want)
				}
			}
			for _, outside := range []string{"login-", "title-"} {
				if strings.Contains(line, outside) {
					t.Errorf("span에 %q가 있음: %s", outside, line)
				}
			}
		})
	}
}

func TestNotesCommandServerURL(t *testing.T) {
	e := newNotesEnv(t, run.Pass)
	e.env["GITHUB_SERVER_URL"] = "https://git.example.com"
	if got := e.invoke(); got.code != 0 {
		t.Fatalf("got = %+v", got)
	}
	md, err := os.ReadFile(filepath.Join(e.out, markdownFile))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(md), "(https://git.example.com/example/demo/pull/9)") {
		t.Errorf("notes.md:\n%s", md)
	}
}

func TestNotesCommandUndecidable(t *testing.T) {
	compare := func(body string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) { _, _ = fmt.Fprint(w, body) }
	}
	for name, tc := range map[string]struct {
		api    http.HandlerFunc
		reason run.Reason
	}{
		"range_not_ahead": {compare(`{"status":"behind"}`), run.RangeNotAhead},
		"range_limit":     {compare(`{"status":"ahead","total_commits":501}`), run.RangeLimit},
		"github_api":      {http.NotFound, run.GitHubAPI},
	} {
		t.Run(name, func(t *testing.T) {
			e := newNotesEnv(t, run.Pass)
			e.api = tc.api
			got := e.invoke()
			if got.code != 3 || got.stdout != "notes: not written ("+string(tc.reason)+")\n" {
				t.Errorf("got = %+v", got)
			}
			if files := e.outputs(t); files != "spans.jsonl" {
				t.Errorf("files = %q", files)
			}
			_, span := lastSpan(t, e.out)
			if span["bot.deploy_check.reason"] != string(tc.reason) || span["bot.execution_status"] != "undecidable" {
				t.Errorf("span = %v", span)
			}
		})
	}
}

func TestNotesCommandInputErrors(t *testing.T) {
	noVersion := filepath.Join(t.TempDir(), "result.json")
	if err := os.WriteFile(noVersion, []byte(`{"schema_version":1,"service":"demo","verdict":"pass"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	noVerdict := filepath.Join(t.TempDir(), "result.json")
	body := `{"schema_version":1,"service":"demo","target_version":"v2"}`
	if err := os.WriteFile(noVerdict, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, edit := range map[string]func(*notesEnv) call{
		"no_repo":      func(e *notesEnv) call { return e.invoke("--repo", "") },
		"no_from":      func(e *notesEnv) call { return e.invoke("--from", "") },
		"no_to":        func(e *notesEnv) call { return e.invoke("--to", "") },
		"no_result":    func(e *notesEnv) call { return e.invoke("--result", "") },
		"no_check_url": func(e *notesEnv) call { return e.invoke("--check-url", "") },
		"bad_repo":     func(e *notesEnv) call { return e.invoke("--repo", "example/..") },
		"bad_from":     func(e *notesEnv) call { return e.invoke("--from", "v1...v2") },
		"bad_to":       func(e *notesEnv) call { return e.invoke("--to", "v`2") },
		"http_url":     func(e *notesEnv) call { return e.invoke("--check-url", "http://example.com/1") },
		"script_url":   func(e *notesEnv) call { return e.invoke("--check-url", "javascript:alert(1)") },
		"no_host_url":  func(e *notesEnv) call { return e.invoke("--check-url", "https:///1") },
		"user_url":     func(e *notesEnv) call { return e.invoke("--check-url", "https://u:p@example.com/1") },
		"space_url":    func(e *notesEnv) call { return e.invoke("--check-url", "https://example.com/?a=1 2") },
		"long_url": func(e *notesEnv) call {
			return e.invoke("--check-url", "https://example.com/"+strings.Repeat("a", 2029))
		},
		"server_url":     func(e *notesEnv) call { e.env["GITHUB_SERVER_URL"] = "http://git.example.com"; return e.invoke() },
		"missing_result": func(e *notesEnv) call { return e.invoke("--result", noVersion+".none") },
		"no_version":     func(e *notesEnv) call { return e.invoke("--result", noVersion) },
		"no_verdict":     func(e *notesEnv) call { return e.invoke("--result", noVerdict) },
		"bad_rules":      func(e *notesEnv) call { return e.invoke("--rules", noVersion) },
		"bad_trigger":    func(e *notesEnv) call { return e.invoke("--trigger", "cron") },
		"argument":       func(e *notesEnv) call { return e.invoke("extra") },
		"no_token":       func(e *notesEnv) call { delete(e.env, "GITHUB_TOKEN"); return e.invoke() },
	} {
		t.Run(name, func(t *testing.T) {
			e := newNotesEnv(t, run.Pass)
			if err := os.MkdirAll(e.out, 0o750); err != nil {
				t.Fatal(err)
			}
			for _, f := range []string{notesFile, markdownFile} {
				if err := os.WriteFile(filepath.Join(e.out, f), []byte("{}"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			got := edit(e)
			// 인자 파싱 뒤의 실패는 이전 노트를 남기지 않는다.
			if got.code != 2 || e.requests != 0 || (name != "argument" && e.outputs(t) != "") {
				t.Errorf("got = %+v, requests = %d, files = %q", got, e.requests, e.outputs(t))
			}
		})
	}
}

func TestNotesCommandStorageFailure(t *testing.T) {
	// blocked는 요청을 받는 중에 name 자리를 디렉터리로 만들어 저장을 막는다.
	for name, left := range map[string]string{
		"spans.jsonl": "spans.jsonl",
		notesFile:     "notes.json spans.jsonl",
		markdownFile:  "notes.md spans.jsonl",
	} {
		t.Run(name, func(t *testing.T) {
			e := newNotesEnv(t, run.Pass)
			e.api = func(w http.ResponseWriter, r *http.Request) {
				if err := os.MkdirAll(filepath.Join(e.out, name, "x"), 0o750); err != nil {
					t.Error(err)
				}
				suspectAPI(w, r)
			}
			got := e.invoke()
			if files := e.outputs(t); got.code != 4 || got.stdout != "" || files != left {
				t.Errorf("got = %+v, files = %q, want %q", got, files, left)
			}
		})
	}
}

func TestNotesDispatch(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := dispatch(context.Background(), []string{"notes", "--out", t.TempDir()}, &stdout, &stderr)
	if code != 2 || !strings.Contains(stderr.String(), "--repo, --from, --to") {
		t.Errorf("code = %d, stderr = %s", code, stderr.String())
	}
}
