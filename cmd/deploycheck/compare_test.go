package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/bot-loop/deploy-check/compare"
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
