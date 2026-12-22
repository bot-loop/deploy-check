package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bot-loop/deploy-check/notes"
	"github.com/bot-loop/deploy-check/run"
	"github.com/bot-loop/deploy-check/summary"
)

const responses = "../../summary/testdata/response/"

// newSummarizeEnv는 가짜 API의 PR 둘로 notes 명령을 실행해 둔 폴더를 만든다. 이후 실행에는 토큰을 주지 않는다.
func newSummarizeEnv(t *testing.T) *notesEnv {
	t.Helper()
	e := newNotesEnv(t, run.Pass)
	if got := e.invoke(); got.code != 0 {
		t.Fatalf("notes = %+v", got)
	}
	delete(e.env, "GITHUB_TOKEN")
	return e
}

func summarize(e *notesEnv, args ...string) call {
	var stdout, stderr bytes.Buffer
	args = append([]string{"--notes", filepath.Join(e.out, notesFile)}, args...)
	code := summarizeCommand(context.Background(), args, func(k string) string { return e.env[k] }, &stdout, &stderr)
	return call{code, stdout.String(), stderr.String()}
}

func check(e *notesEnv, response string, extra ...string) call {
	return summarize(e, append([]string{
		"--response", response, "--out", e.out, "--bot-version", "0.2.0", "--trigger", "human", "--data-scope", "internal",
	}, extra...)...)
}

func readOutput(t *testing.T, e *notesEnv) notes.Notes {
	t.Helper()
	n, err := readNotes(filepath.Join(e.out, notesFile))
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func read(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func writeResponse(t *testing.T, r summary.Response) string {
	t.Helper()
	data, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "response.json")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestSummarizeSpanCounts(t *testing.T) {
	e := newSummarizeEnv(t)
	got := check(e, writeResponse(t, summary.Response{
		Provider: "fake", Model: "fake-model", InputTokens: 10, OutputTokens: 5,
		Sentences: []string{"검사를 고침 (#9).", "근거 없음.", "없는 번호 (#99)."},
	}))
	if got.code != 0 || got.stdout != "summarize: 1 sentences kept, 2 removed\n" {
		t.Fatalf("got = %+v", got)
	}
	if files := e.outputs(t); files != "notes.json notes.md spans.jsonl" {
		t.Fatalf("files = %q", files)
	}
	n := readOutput(t, e)
	if n.Summary == nil || n.Summary.Model != "fake-model" || len(n.Summary.Sentences) != 1 || len(n.Summary.Removed) != 2 ||
		len(n.Sections) != 1 {
		t.Errorf("notes = %+v", n)
	}
	md := read(t, filepath.Join(e.out, markdownFile))
	if !strings.Contains(md, "## 요약\n\n- 검사를 고침 \\([#9](https://github.com/example/demo/pull/9)\\)\\.\n") ||
		strings.Contains(md, "근거 없음") || strings.Contains(md, "99") {
		t.Errorf("notes.md:\n%s", md)
	}
	line, span := lastSpan(t, e.out)
	for k, want := range map[string]any{
		"bot.deploy_check.kind": "summary", "bot.deploy_check.summary_kept": float64(1),
		"bot.deploy_check.summary_removed": float64(2), "bot.task_key": "demo@v2", "bot.expected_source": "rule",
		"bot.rule_version": n.RulesDigest, "bot.execution_status": "success", "bot.deploy_check.reason": nil,
		"gen_ai.provider.name": "fake", "gen_ai.request.model": "fake-model",
		"gen_ai.usage.input_tokens": float64(10), "gen_ai.usage.output_tokens": float64(5),
	} {
		if span[k] != want {
			t.Errorf("%s = %v, want %v", k, span[k], want)
		}
	}
	if strings.Contains(line, "근거") || strings.Contains(line, "title-") {
		t.Errorf("span에 문장이나 제목이 있음: %s", line)
	}
}

func TestSummarizeAllRemoved(t *testing.T) {
	e := newSummarizeEnv(t)
	rules := read(t, filepath.Join(e.out, markdownFile))
	// 앞선 요약이 있어도 남지 않는다.
	if got := check(e, writeResponse(t, summary.Response{Sentences: []string{"고침 (#9)."}})); got.code != 0 {
		t.Fatalf("got = %+v", got)
	}
	got := check(e, writeResponse(t, summary.Response{Sentences: []string{"없는 번호 (#99)."}}))
	if got.code != 3 || got.stdout != "summarize: 0 sentences kept, 1 removed (summary_empty)\n" {
		t.Fatalf("got = %+v", got)
	}
	if md := read(t, filepath.Join(e.out, markdownFile)); md != rules {
		t.Errorf("notes.md:\n%s", md)
	}
	_, span := lastSpan(t, e.out)
	for k, want := range map[string]any{
		"bot.deploy_check.reason": "summary_empty", "bot.execution_status": "undecidable",
		"bot.deploy_check.summary_kept": float64(0), "bot.deploy_check.summary_removed": float64(1),
		"gen_ai.provider.name": nil, "gen_ai.request.model": nil,
		"gen_ai.usage.input_tokens": nil, "gen_ai.usage.output_tokens": nil,
	} {
		if span[k] != want {
			t.Errorf("%s = %v, want %v", k, span[k], want)
		}
	}
}

func TestSummarizeServerURL(t *testing.T) {
	e := newSummarizeEnv(t)
	e.env["GITHUB_SERVER_URL"] = "https://git.example.com"
	if got := check(e, writeResponse(t, summary.Response{Sentences: []string{"고침 (#9)."}})); got.code != 0 {
		t.Fatalf("got = %+v", got)
	}
	md := read(t, filepath.Join(e.out, markdownFile))
	if strings.Contains(md, "https://github.com/") || strings.Count(md, "https://git.example.com/example/demo/pull/9") != 2 {
		t.Errorf("notes.md:\n%s", md)
	}
}

func TestSummarizeInvalidResponse(t *testing.T) {
	for name, response := range map[string]func(*testing.T) string{
		"not_json": func(*testing.T) string { return responses + "invalid.json" },
		"missing":  func(t *testing.T) string { return writeResponse(t, summary.Response{Model: "m"}) },
		"too_many": func(t *testing.T) string { return writeResponse(t, summary.Response{Sentences: make([]string, 101)}) },
	} {
		t.Run(name, func(t *testing.T) {
			e := newSummarizeEnv(t)
			before := read(t, filepath.Join(e.out, notesFile)) + read(t, filepath.Join(e.out, markdownFile))
			got := check(e, response(t))
			if got.code != 3 || got.stdout != "summarize: not written (summary_empty)\n" {
				t.Errorf("got = %+v", got)
			}
			if after := read(t, filepath.Join(e.out, notesFile)) + read(t, filepath.Join(e.out, markdownFile)); after != before {
				t.Errorf("노트가 바뀜:\n%s", after)
			}
			_, span := lastSpan(t, e.out)
			if span["bot.deploy_check.reason"] != "summary_empty" || span["bot.execution_status"] != "undecidable" {
				t.Errorf("span = %v", span)
			}
		})
	}
}

func TestSummarizeRequest(t *testing.T) {
	e := newSummarizeEnv(t)
	path := filepath.Join(e.out, "summary-request.json")
	got := summarize(e, "--request-out", path)
	if got.code != 0 || got.stdout != "summarize: request with 2 pull requests\n" {
		t.Fatalf("got = %+v", got)
	}
	var req summary.Request
	data := read(t, path)
	if err := json.Unmarshal([]byte(data), &req); err != nil {
		t.Fatal(err)
	}
	if len(req.Data) != 2 || req.Data[0].Section == "" || !strings.Contains(req.Data[0].Title, "title-") {
		t.Errorf("request = %+v", req)
	}
	for _, outside := range []string{"example/demo", "example.com", "login-", e.env["GITHUB_API_URL"]} {
		if strings.Contains(data, outside) {
			t.Errorf("요청에 %q가 있음: %s", outside, data)
		}
	}

	// 실패한 실행은 이전 요청을 남기지 않는다.
	if err := os.WriteFile(filepath.Join(e.out, notesFile), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := summarize(e, "--request-out", path); got.code != 2 {
		t.Errorf("got = %+v", got)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("이전 요청이 남음: %v", err)
	}
}

func TestSummarizeInputErrors(t *testing.T) {
	// edit은 notes.json의 한 곳을 바꾼 뒤 검사한다.
	edit := func(old, replacement string) func(*testing.T, *notesEnv) call {
		return func(t *testing.T, e *notesEnv) call {
			path := filepath.Join(e.out, notesFile)
			data := read(t, path)
			if !strings.Contains(data, old) {
				t.Fatalf("%q가 없음: %s", old, data)
			}
			if err := os.WriteFile(path, []byte(strings.Replace(data, old, replacement, 1)), 0o600); err != nil {
				t.Fatal(err)
			}
			return check(e, responses+"grounded.json")
		}
	}
	with := func(extra ...string) func(*testing.T, *notesEnv) call {
		return func(_ *testing.T, e *notesEnv) call { return check(e, responses+"grounded.json", extra...) }
	}
	for name, invoke := range map[string]func(*testing.T, *notesEnv) call{
		"no_notes":         with("--notes", ""),
		"missing_notes":    with("--notes", "none.json"),
		"both_forms":       with("--request-out", "request.json"),
		"no_form":          with("--response", ""),
		"argument":         with("extra"),
		"bad_flag":         with("--unknown"),
		"bad_trigger":      with("--trigger", "cron"),
		"customer_data":    with("--data-scope", "customer"),
		"missing_response": with("--response", "none.json"),
		"server_url": func(_ *testing.T, e *notesEnv) call {
			e.env["GITHUB_SERVER_URL"] = "http://git.example.com"
			return check(e, responses+"grounded.json")
		},
		"request_over_notes": func(_ *testing.T, e *notesEnv) call {
			return summarize(e, "--request-out", filepath.Join(e.out, ".", notesFile))
		},
		"schema_version": edit(`"schema_version": 1`, `"schema_version": 2`),
		"no_service":     edit(`"service": "demo"`, `"service": ""`),
		"no_version":     edit(`"target_version": "v2"`, `"target_version": ""`),
		"bad_repository": edit(`"repository": "example/demo"`, `"repository": "a)/b"`),
		"bad_from":       edit(`"from": "v1"`, `"from": "v1`+"`"+`"`),
		"bad_to":         edit(`"to": "v2"`, `"to": "v2\n## x"`),
		"bad_verdict":    edit(`"verdict": "pass"`, `"verdict": "ok"`),
		"bad_url":        edit(`"url": "https://`, `"url": "http://`),
		"no_digest": func(t *testing.T, e *notesEnv) call {
			n := readOutput(t, e)
			n.RulesDigest = ""
			data, err := json.Marshal(n)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(e.out, notesFile), data, 0o600); err != nil {
				t.Fatal(err)
			}
			return check(e, responses+"grounded.json")
		},
		"unknown_field": edit(`"service": "demo"`, `"service": "demo", "extra": 1`),
		"two_values":    edit("\n}\n", "\n}\n{}\n"),
	} {
		t.Run(name, func(t *testing.T) {
			e := newSummarizeEnv(t)
			md := read(t, filepath.Join(e.out, markdownFile))
			spans := read(t, filepath.Join(e.out, "spans.jsonl"))
			got := invoke(t, e)
			if got.code != 2 || read(t, filepath.Join(e.out, markdownFile)) != md ||
				read(t, filepath.Join(e.out, "spans.jsonl")) != spans || e.outputs(t) != "notes.json notes.md spans.jsonl" {
				t.Errorf("got = %+v, files = %q", got, e.outputs(t))
			}
		})
	}
}

func TestSummarizeStorageFailure(t *testing.T) {
	e := newSummarizeEnv(t)
	spans := filepath.Join(e.out, "spans.jsonl")
	if err := os.Remove(spans); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(spans, 0o750); err != nil {
		t.Fatal(err)
	}
	before := read(t, filepath.Join(e.out, notesFile)) + read(t, filepath.Join(e.out, markdownFile))
	for name, response := range map[string]string{"grounded": "grounded.json", "invalid": "invalid.json"} {
		t.Run(name, func(t *testing.T) {
			got := check(e, responses+response)
			after := read(t, filepath.Join(e.out, notesFile)) + read(t, filepath.Join(e.out, markdownFile))
			if got.code != 4 || after != before || e.outputs(t) != "notes.json notes.md spans.jsonl" {
				t.Errorf("got = %+v, files = %q", got, e.outputs(t))
			}
		})
	}
}

func TestSummarizeDispatch(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := dispatch(context.Background(), []string{"summarize"}, &stdout, &stderr)
	if code != 2 || !strings.Contains(stderr.String(), "--request-out or --response") {
		t.Errorf("code = %d, stderr = %s", code, stderr.String())
	}
}
