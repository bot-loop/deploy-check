package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/bot-loop/deploy-check/compare"
	"github.com/bot-loop/deploy-check/run"
)

func compareServer(t *testing.T, sent *atomic.Int64, body string) string {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if sent != nil {
			sent.Add(1)
		}
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(s.Close)
	return s.URL
}

func requestsFile(t *testing.T, method string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "requests.yaml")
	content := "schema_version: 1\nservice: demo\nrequests:\n  - {name: a, method: " + method + ", path: /a}\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func compareArgs(primary, secondary, candidate, requests, out string) []string {
	return []string{
		"compare", "--primary", primary, "--secondary", secondary, "--candidate", candidate,
		"--requests", requests, "--target-version", "v2",
		"--bot-version", "0.2.0", "--trigger", "human", "--data-scope", "internal", "--out", out,
	}
}

func runDispatch(args []string) (int, string, string) {
	var stdout, stderr bytes.Buffer
	code := dispatch(context.Background(), args, &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

func TestCompareCommand(t *testing.T) {
	for _, tc := range []struct {
		name, candidate string
		code            int
		verdict         string
	}{
		{"pass", `{"total":3}`, exitPass, "pass"},
		{"fail", `{"total":4}`, exitFail, "fail"},
		{"undecidable", strings.Repeat(" ", 1<<20+1), exitUndecidable, "undecidable"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out := filepath.Join(t.TempDir(), "out")
			base := compareServer(t, nil, `{"total":3}`)
			code, stdout, stderr := runDispatch(compareArgs(
				base, compareServer(t, nil, `{"total":3}`), compareServer(t, nil, tc.candidate),
				requestsFile(t, "GET"), out))
			if code != tc.code || !strings.HasPrefix(stdout, "verdict: "+tc.verdict) {
				t.Fatalf("code = %d, stdout = %q, stderr = %q", code, stdout, stderr)
			}
			data, err := os.ReadFile(filepath.Join(out, "compare.json"))
			if err != nil {
				t.Fatal(err)
			}
			var report compare.Report
			if err := json.Unmarshal(data, &report); err != nil {
				t.Fatal(err)
			}
			if string(report.Verdict) != tc.verdict || report.Repeat != 3 {
				t.Fatalf("report = %s", data)
			}
			spans, err := os.ReadFile(filepath.Join(out, "spans.jsonl"))
			if err != nil {
				t.Fatal(err)
			}
			status := "success"
			if tc.code == exitUndecidable {
				status = "undecidable"
			}
			for _, want := range []string{
				`"bot.deploy_check.kind":"compare"`, `"bot.expected_source":"previous_run"`,
				`"bot.task_key":"demo@v2"`, `"bot.rule_version":"` + report.RequestsDigest + `"`,
				`"bot.execution_status":"` + status + `"`,
			} {
				if !strings.Contains(string(spans), want) {
					t.Errorf("%s 없음: %s", want, spans)
				}
			}
		})
	}
}

func TestCompareSpanOmitsValues(t *testing.T) {
	out := t.TempDir()
	base := compareServer(t, nil, `{"field-name":"value-old","noisy-key":1}`)
	candidate := compareServer(t, nil, `{"field-name":"value-new","noisy-key":1}`)
	code, stdout, stderr := runDispatch(compareArgs(
		base, compareServer(t, nil, `{"field-name":"value-old","noisy-key":2}`), candidate, requestsFile(t, "GET"), out))
	if code != exitFail || !strings.Contains(stdout, "| candidate: value-new") {
		t.Fatalf("code = %d, stdout = %q, stderr = %q", code, stdout, stderr)
	}
	spans, err := os.ReadFile(filepath.Join(out, "spans.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	for _, leak := range []string{"value-old", "value-new", "field-name", "noisy-key", "127.0.0.1", "/a"} {
		if strings.Contains(string(spans), leak) {
			t.Errorf("span에 %q가 있음: %s", leak, spans)
		}
	}
	for _, want := range []string{`"bot.deploy_check.difference_count":1`, `"bot.deploy_check.noise_count":1`} {
		if !strings.Contains(string(spans), want) {
			t.Errorf("%s 없음: %s", want, spans)
		}
	}
}

// 대상이 만든 필드 이름과 값은 CI 명령으로 읽히지 않아야 한다.
func TestComparePrintQuotes(t *testing.T) {
	base := compareServer(t, nil, `{"a":"x"}`)
	evil := compareServer(t, nil, `{"a":"x\n::error::boom","b\r::warning::c":1}`)
	_, stdout, _ := runDispatch(compareArgs(
		base, compareServer(t, nil, `{"a":"x"}`), evil, requestsFile(t, "GET"), t.TempDir()))
	for _, line := range strings.Split(stdout, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "::") {
			t.Fatalf("명령 줄: %q", stdout)
		}
	}
	if !strings.Contains(stdout, "::error::boom") {
		t.Fatalf("값이 없음: %q", stdout)
	}
}

func TestCompareCommandRejectsWrites(t *testing.T) {
	var sent atomic.Int64
	args := func(out string) []string {
		return compareArgs(compareServer(t, &sent, `{}`), compareServer(t, &sent, `{}`),
			compareServer(t, &sent, `{}`), requestsFile(t, "POST"), out)
	}
	code, _, stderr := runDispatch(args(t.TempDir()))
	if code != exitUsage || !strings.Contains(stderr, "--allow-writes") || sent.Load() != 0 {
		t.Fatalf("code = %d, sent = %d, stderr = %q", code, sent.Load(), stderr)
	}
	code, _, stderr = runDispatch(append(args(t.TempDir()), "--allow-writes"))
	if code != exitPass || sent.Load() != 9 {
		t.Fatalf("code = %d, sent = %d, stderr = %q", code, sent.Load(), stderr)
	}
}

func TestCompareCommandRejectsSecretHeaders(t *testing.T) {
	for _, header := range []string{"X-Api-Key", "Proxy-Authorization"} {
		t.Run(header, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "requests.yaml")
			content := "schema_version: 1\nservice: demo\nrequests:\n" +
				"  - {name: a, method: GET, path: /a, headers: {" + header + ": secret-value}}\n"
			if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
			var sent atomic.Int64
			code, stdout, stderr := runDispatch(compareArgs(compareServer(t, &sent, `{}`), compareServer(t, &sent, `{}`),
				compareServer(t, &sent, `{}`), path, t.TempDir()))
			if code != exitUsage || !strings.Contains(stderr, header) || sent.Load() != 0 {
				t.Fatalf("code = %d, sent = %d, stderr = %q", code, sent.Load(), stderr)
			}
			if strings.Contains(stdout+stderr, "secret-value") {
				t.Fatalf("출력에 헤더 값이 있음: stdout = %q, stderr = %q", stdout, stderr)
			}
		})
	}
}

func TestCompareCommandUsage(t *testing.T) {
	var sent atomic.Int64
	a, b, c := compareServer(t, &sent, `{}`), compareServer(t, &sent, `{}`), compareServer(t, &sent, `{}`)
	requests := requestsFile(t, "GET")
	for name, args := range map[string][]string{
		"no_primary":  compareArgs("", b, c, requests, ""),
		"no_requests": compareArgs(a, b, c, "", ""),
		"bad_file":    compareArgs(a, b, c, filepath.Join(t.TempDir(), "none"), ""),
		"same_target": compareArgs(a, a, c, requests, ""),
		"data_scope":  append(compareArgs(a, b, c, requests, ""), "--data-scope", "customer"),
		"repeat":      append(compareArgs(a, b, c, requests, ""), "--repeat", "0"),
		"argument":    append(compareArgs(a, b, c, requests, ""), "extra"),
	} {
		t.Run(name, func(t *testing.T) {
			out := t.TempDir()
			stale := filepath.Join(out, "compare.json")
			if err := os.WriteFile(stale, []byte(`{"verdict":"pass"}`), 0o600); err != nil {
				t.Fatal(err)
			}
			code, stdout, stderr := runDispatch(append(args, "--out", out))
			if code != exitUsage || stdout != "" {
				t.Fatalf("code = %d, stdout = %q, stderr = %q", code, stdout, stderr)
			}
			// 인자 해석 뒤에 거부한 실행은 이전 결과를 남기지 않는다.
			if _, err := os.Stat(stale); name != "argument" && !os.IsNotExist(err) {
				t.Errorf("이전 compare.json이 남음: %v", err)
			}
		})
	}
	if sent.Load() != 0 {
		t.Fatalf("보낸 요청 = %d", sent.Load())
	}
}

func TestCompareCommandSaveFailure(t *testing.T) {
	out := t.TempDir()
	// spans.jsonl 자리에 폴더가 있으면 span을 붙이지 못한다.
	if err := os.Mkdir(filepath.Join(out, "spans.jsonl"), 0o750); err != nil {
		t.Fatal(err)
	}
	code, _, _ := runDispatch(compareArgs(compareServer(t, nil, `{}`), compareServer(t, nil, `{}`),
		compareServer(t, nil, `{}`), requestsFile(t, "GET"), out))
	entries, err := os.ReadDir(out)
	if err != nil {
		t.Fatal(err)
	}
	if code != exitRecord || len(entries) != 1 {
		t.Fatalf("code = %d, entries = %v", code, entries)
	}
}

// logServer는 요청마다 path에 text를 덧붙인다.
func logServer(t *testing.T, sent *atomic.Int64, path, text string) string {
	t.Helper()
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		sent.Add(1)
		f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			t.Error(err)
			return
		}
		_, werr := f.WriteString(text)
		if err := errors.Join(werr, f.Close()); err != nil {
			t.Error(err)
		}
		_, _ = io.WriteString(w, `{}`)
	}))
	t.Cleanup(s.Close)
	return s.URL
}

func logArgs(t *testing.T, sent *atomic.Int64, out, candidate string) (args, paths []string) {
	t.Helper()
	dir := t.TempDir()
	paths = []string{filepath.Join(dir, "p.log"), filepath.Join(dir, "s.log"), filepath.Join(dir, "c.log")}
	base := `{"kind":"kept-kind"}` + "\n" + `{"kind":"::error::gone"}` + "\n"
	args = compareArgs(logServer(t, sent, paths[0], base), logServer(t, sent, paths[1], base),
		logServer(t, sent, paths[2], candidate), requestsFile(t, "GET"), out)
	return append(args, "--primary-log", paths[0], "--secondary-log", paths[1], "--candidate-log", paths[2],
		"--log-field", "kind", "--log-settle", "0s"), paths
}

func TestCompareCommandLogs(t *testing.T) {
	var sent atomic.Int64
	out := t.TempDir()
	args, _ := logArgs(t, &sent, out, `{"kind":"kept-kind"}`+"\n"+`{"kind":"new-kind"}`+"\n")
	code, stdout, stderr := runDispatch(args)
	for _, want := range []string{
		"verdict: fail\n", "logs: fail (missing 1, added 1, noise 0, unparsed 0/0/0)",
		"| missing: ::error::gone", "| added: new-kind",
	} {
		if code != exitFail || !strings.Contains(stdout, want) {
			t.Fatalf("code = %d, stdout = %q, stderr = %q, want %q", code, stdout, stderr, want)
		}
	}
	data, err := os.ReadFile(filepath.Join(out, "compare.json"))
	if err != nil {
		t.Fatal(err)
	}
	var report compare.Report
	if err := json.Unmarshal(data, &report); err != nil {
		t.Fatal(err)
	}
	if report.Logs == nil || !slices.Equal(report.Logs.Missing, []string{"::error::gone"}) {
		t.Fatalf("report = %s", data)
	}
	spans, err := os.ReadFile(filepath.Join(out, "spans.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(spans), `"bot.deploy_check.log_missing_count":1`) {
		t.Errorf("log_missing_count 없음: %s", spans)
	}
	for _, leak := range []string{"gone", "new-kind", "kept-kind", "p.log"} {
		if strings.Contains(string(spans), leak) {
			t.Errorf("span에 %q가 있음: %s", leak, spans)
		}
	}
}

func TestCompareCommandLogsUnreadable(t *testing.T) {
	var sent atomic.Int64
	out := t.TempDir()
	args, paths := logArgs(t, &sent, out, "")
	if err := os.Remove(paths[2]); err != nil {
		t.Fatal(err)
	}
	code, stdout, stderr := runDispatch(args)
	if code != exitUndecidable || sent.Load() != 0 || !strings.HasPrefix(stdout, "verdict: undecidable (log_unreadable)") {
		t.Fatalf("code = %d, sent = %d, stdout = %q, stderr = %q", code, sent.Load(), stdout, stderr)
	}
}

func TestCompareCommandLogUsage(t *testing.T) {
	var sent atomic.Int64
	args, paths := logArgs(t, &sent, t.TempDir(), "")
	for name, extra := range map[string][]string{
		"partial":   {"--secondary-log", ""},
		"only_one":  {"--primary-log", "", "--secondary-log", ""},
		"same_file": {"--candidate-log", paths[0]},
		"settle":    {"--log-settle", "61s"},
		"field":     {"--log-field", ""},
	} {
		t.Run(name, func(t *testing.T) {
			code, stdout, stderr := runDispatch(append(slices.Clone(args), extra...))
			if code != exitUsage || stdout != "" {
				t.Fatalf("code = %d, stdout = %q, stderr = %q", code, stdout, stderr)
			}
		})
	}
	if sent.Load() != 0 {
		t.Fatalf("보낸 요청 = %d", sent.Load())
	}
}

func TestComparePrintCause(t *testing.T) {
	var out strings.Builder
	printReport(&out, compare.Report{
		Verdict: run.Undecidable, Reason: run.RequestError,
		Requests: []compare.RequestResult{{
			Name: "a", Method: "GET", Path: "/a",
			Verdict: run.Undecidable, Reason: run.RequestError, Cause: "connection_refused",
		}},
	})
	if !strings.Contains(out.String(), "differences 0)\n  cause: connection_refused\n") {
		t.Fatalf("output = %q", out.String())
	}
}
