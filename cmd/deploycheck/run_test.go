package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/bot-loop/deploy-check/run"
	"github.com/bot-loop/deploy-check/runrecord"
)

const passSuite = "../../run/testdata/suite/pass"

// fakeHurl은 report를 보고서로 쓰고 exit 코드로 끝나는 셸 스크립트다. extra는 그 전에 실행한다.
func fakeHurl(t *testing.T, report string, exit, extra string) string {
	t.Helper()
	script := `#!/bin/sh
if [ "$1" = --version ]; then
	echo "hurl 8.1.0 (fake)"
	exit 0
fi
while [ $# -gt 0 ]; do
	if [ "$1" = --report-json ]; then report=$2; fi
	shift
done
` + extra + `
mkdir -p "$report"
cat > "$report/report.json" <<'REPORT'
` + report + `
REPORT
exit ` + exit + "\n"
	path := filepath.Join(t.TempDir(), "hurl")
	if err := os.WriteFile(path, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	return path
}

const (
	passReport = `[{"filename":"./smoke.hurl","success":true,"entries":[{"index":1,"asserts":[{"success":true,"line":2}]},{"index":2,"asserts":[{"success":true,"line":5}]}]}]`
	failReport = `[{"filename":"./smoke.hurl","success":false,"entries":[{"index":1,"asserts":[{"success":false,"line":2,"message":"first\n::error::second\r::error::third\r\n##[error]fourth"}]}]}]`
)

type call struct {
	code           int
	stdout, stderr string
}

func invoke(args ...string) call {
	var stdout, stderr bytes.Buffer
	code := dispatch(context.Background(), append([]string{"run"}, args...), &stdout, &stderr)
	return call{code, stdout.String(), stderr.String()}
}

var recordArgs = []string{"--target-version", "v2", "--bot-version", "0.1.0", "--trigger", "human", "--data-scope", "internal"}

func runArgs(hurlPath, out string) []string {
	return append([]string{"--suite", passSuite, "--target", "http://127.0.0.1:1", "--hurl", hurlPath, "--out", out}, recordArgs...)
}

func readSpans(t *testing.T, out string) []string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(out, "spans.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
}

func readResult(t *testing.T, out string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(out, "result.json"))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestRunCommandExitCodes(t *testing.T) {
	for name, tc := range map[string]struct {
		hurl    string
		code    int
		verdict string
		stdout  []string
	}{
		"pass": {
			fakeHurl(t, passReport, "0", ""), exitPass, "pass",
			[]string{"verdict: pass\n", "smoke.hurl: pass (requests 2, asserts 2)\n"},
		},
		"fail": {
			fakeHurl(t, failReport, "4", ""), exitFail, "fail",
			[]string{"verdict: fail\n", "  request 1, line 2\n    | first\n    | ::error::second\n    | ::error::third\n    | ## [error]fourth\n"},
		},
		"undecidable": {
			fakeHurl(t, passReport, "1", "echo broken >&2"), exitUndecidable, "undecidable",
			[]string{"verdict: undecidable (tool_exit)\n  | broken\n"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			out := t.TempDir()
			got := invoke(runArgs(tc.hurl, out)...)
			if got.code != tc.code {
				t.Fatalf("code = %d, stderr = %s", got.code, got.stderr)
			}
			for _, want := range tc.stdout {
				if !strings.Contains(got.stdout, want) {
					t.Errorf("stdout = %q, want %q", got.stdout, want)
				}
			}
			res := readResult(t, out)
			if !strings.Contains(res, `"verdict": "`+tc.verdict+`"`) || !strings.Contains(res, `"target_version": "v2"`) {
				t.Errorf("result = %s", res)
			}
			spans := readSpans(t, out)
			if len(spans) != 1 || !strings.Contains(spans[0], `"bot.deploy_check.verdict":"`+tc.verdict+`"`) ||
				!strings.Contains(spans[0], `"bot.task_key":"pass@v2"`) {
				t.Errorf("spans = %v", spans)
			}
		})
	}
}

func TestRunCommandUsage(t *testing.T) {
	out := t.TempDir()
	ran := filepath.Join(t.TempDir(), "ran")
	hurl := fakeHurl(t, passReport, "0", "touch "+ran)
	valid := runArgs(hurl, out)
	// with는 valid 뒤에 플래그를 덧붙인다. 같은 플래그는 뒤의 값이 이긴다.
	with := func(extra ...string) []string { return append(append([]string{}, valid...), extra...) }
	cases := map[string]struct {
		args []string
		want string
	}{
		"unknown flag":      {with("--nope"), "-nope"},
		"extra argument":    {with("extra"), `"extra"`},
		"no suite":          {with("--suite", ""), "--suite"},
		"no target":         {with("--target", ""), "--target"},
		"bad target":        {with("--target", "127.0.0.1:1"), "target"},
		"zero timeout":      {with("--timeout", "0s"), "timeout"},
		"bad trigger":       {with("--trigger", "cron"), "--trigger"},
		"no bot version":    {with("--bot-version", ""), "--bot-version"},
		"no target version": {with("--target-version", ""), "--target-version"},
		"no data scope":     {with("--data-scope", ""), "--data-scope"},
	}
	for name, tc := range cases {
		if got := invoke(tc.args...); got.code != exitUsage || !strings.Contains(got.stderr, tc.want) {
			t.Errorf("%s: code = %d, stderr = %q", name, got.code, got.stderr)
		}
		assertNothingRan(t, out, ran)
	}
}

// assertNothingRan은 Hurl을 실행하지 않았고 결과와 기록이 없는지 본다.
func assertNothingRan(t *testing.T, out, ran string) {
	t.Helper()
	for _, path := range []string{ran, filepath.Join(out, "result.json"), filepath.Join(out, "spans.jsonl")} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("%s exists (%v)", path, err)
		}
	}
}

func TestRunCommandRejectsCustomerScope(t *testing.T) {
	out := t.TempDir()
	ran := filepath.Join(t.TempDir(), "ran")
	got := invoke(append(runArgs(fakeHurl(t, passReport, "0", "touch "+ran), out), "--data-scope", "customer")...)
	if got.code != exitUsage || !strings.Contains(got.stderr, "--data-scope") {
		t.Fatalf("code = %d, stderr = %s", got.code, got.stderr)
	}
	assertNothingRan(t, out, ran)
}

// span을 만들지 못한 실행은 결과 파일을 남기지 않는다.
func TestSaveRejectsInvalidSpan(t *testing.T) {
	dir := t.TempDir()
	err := save(dir, runrecord.Run{})
	entries, rerr := os.ReadDir(dir)
	if rerr != nil {
		t.Fatal(rerr)
	}
	if err == nil || len(entries) != 0 {
		t.Errorf("err = %v, entries = %v", err, entries)
	}
}

func TestRunCommandSpanWriteFailure(t *testing.T) {
	out := t.TempDir()
	if err := os.Mkdir(filepath.Join(out, "spans.jsonl"), 0o700); err != nil {
		t.Fatal(err)
	}
	got := invoke(runArgs(fakeHurl(t, passReport, "0", ""), out)...)
	if got.code != exitRecord || !strings.Contains(got.stderr, "spans.jsonl") {
		t.Fatalf("code = %d, stderr = %s", got.code, got.stderr)
	}
	entries, err := os.ReadDir(out)
	if err != nil {
		t.Fatal(err)
	}
	// result.json도 임시 파일도 남지 않는다.
	if len(entries) != 1 {
		t.Fatalf("entries = %v", entries)
	}
}

func TestRunCommandRemovesStaleResult(t *testing.T) {
	out := t.TempDir()
	if got := invoke(runArgs(fakeHurl(t, passReport, "0", ""), out)...); got.code != exitPass {
		t.Fatalf("code = %d, stderr = %s", got.code, got.stderr)
	}
	got := invoke(append(runArgs(fakeHurl(t, passReport, "0", ""), out), "--suite", t.TempDir())...)
	if got.code != exitUsage {
		t.Fatalf("code = %d, stderr = %s", got.code, got.stderr)
	}
	if _, err := os.Stat(filepath.Join(out, "result.json")); !os.IsNotExist(err) {
		t.Fatalf("stale result remains: %v", err)
	}
}

func TestRunCommandCannotRemoveResult(t *testing.T) {
	out := t.TempDir()
	if err := os.MkdirAll(filepath.Join(out, "result.json", "keep"), 0o700); err != nil {
		t.Fatal(err)
	}
	ran := filepath.Join(t.TempDir(), "ran")
	got := invoke(runArgs(fakeHurl(t, passReport, "0", "touch "+ran), out)...)
	if got.code != exitRecord {
		t.Fatalf("code = %d, stderr = %s", got.code, got.stderr)
	}
	if _, err := os.Stat(ran); !os.IsNotExist(err) {
		t.Fatalf("hurl ran: %v", err)
	}
}

func TestRunCommandCannotWriteResult(t *testing.T) {
	out := t.TempDir()
	block := "mkdir -p " + filepath.Join(out, "result.json", "keep")
	got := invoke(runArgs(fakeHurl(t, passReport, "0", block), out)...)
	if got.code != exitRecord {
		t.Fatalf("code = %d, stderr = %s", got.code, got.stderr)
	}
}

func TestRunCommandRejectsLintViolation(t *testing.T) {
	out := t.TempDir()
	ran := filepath.Join(t.TempDir(), "ran")
	got := invoke(append(runArgs(fakeHurl(t, passReport, "0", "touch "+ran), out),
		"--suite", "../../suite/testdata/violations/option/svc")...)
	if got.code != exitUsage || !strings.Contains(got.stderr, "\nsvc/skip.hurl:3: option: ") {
		t.Fatalf("code = %d, stderr = %s", got.code, got.stderr)
	}
	for _, path := range []string{ran, filepath.Join(out, "result.json")} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("%s exists (%v)", path, err)
		}
	}
}

func TestRunCommandNeutralizesFileName(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "svc")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{
		"meta.yaml":       "service: svc\nowner: platform-team\nexpected_source: human\n",
		"##[error]a.hurl": "GET {{base_url}}/a\nHTTP 404\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	got := invoke(append(runArgs(fakeHurl(t, passReport, "0", ""), t.TempDir()), "--suite", dir)...)
	if got.code != exitUsage || !strings.Contains(got.stderr, "## [error]a.hurl") ||
		strings.Contains(got.stdout+got.stderr, "##[") {
		t.Fatalf("%+v", got)
	}
}

func TestRunCommandNeutralizesError(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "##[error]x")
	got := invoke(append(runArgs(fakeHurl(t, passReport, "0", ""), t.TempDir()), "--suite", missing)...)
	if got.code != exitUsage || !strings.Contains(got.stderr, "## [error]x") || strings.Contains(got.stderr, "##[") {
		t.Fatalf("%+v", got)
	}
}

func TestPrintResultNeutralizesFileName(t *testing.T) {
	for name, want := range map[string]string{
		"smoke.hurl":           "smoke.hurl",
		"##[error]a.hurl":      `"## [error]a.hurl"`,
		"::error::a.hurl":      `"::error::a.hurl"`,
		"a\n::error::b.hurl":   `"a\n::error::b.hurl"`,
		"a\r::error::b.hurl":   `"a\r::error::b.hurl"`,
		"a\r\n##[error]b.hurl": `"a\r\n## [error]b.hurl"`,
	} {
		var out bytes.Buffer
		printResult(&out, run.Result{Verdict: run.Pass, Files: []run.FileResult{{Name: name, Verdict: run.Pass}}})
		if got := out.String(); got != "verdict: pass\n"+want+": pass (requests 0, asserts 0)\n" {
			t.Errorf("%q: stdout = %q", name, got)
		}
	}
}

// versionServer는 요청마다 next가 준 버전을 헤더에 싣는다.
func versionServer(t *testing.T, next func(n int) string) string {
	t.Helper()
	var mu sync.Mutex
	n := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		n++
		w.Header().Set("X-Demo-Version", next(n))
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func TestRunResultLine(t *testing.T) {
	out := t.TempDir()
	target := versionServer(t, func(int) string { return "v2" })
	got := invoke(append(runArgs(fakeHurl(t, failReport, "4", ""), out), "--target", target, "--result-line",
		"--run-id", "0123456789abcdef", "--version-path", "/healthz", "--version-header", "X-Demo-Version")...)
	line, ok := strings.CutPrefix(got.stdout, "deploycheck-result: ")
	if got.code != 1 || !ok || strings.Count(got.stdout, "\n") != 1 {
		t.Fatalf("code = %d, stdout = %q, stderr = %q", got.code, got.stdout, got.stderr)
	}
	var res run.Result
	if err := json.Unmarshal([]byte(line), &res); err != nil {
		t.Fatal(err)
	}
	if res.RunID != "0123456789abcdef" || !res.VersionChecked || res.TargetVersion != "v2" || res.Verdict != run.Fail {
		t.Errorf("result = %+v", res)
	}
	if span := readSpans(t, out)[0]; !strings.Contains(span, `"bot.deploy_check.run_id":"0123456789abcdef"`) ||
		!strings.Contains(span, `"bot.deploy_check.version_checked":true`) {
		t.Errorf("span = %s", span)
	}
}

func TestPrintResultLineLimit(t *testing.T) {
	var w bytes.Buffer
	if err := printResultLine(&w, run.Result{Detail: strings.Repeat("x", maxResultLine)}); err == nil || w.Len() != 0 {
		t.Errorf("err = %v, wrote %d", err, w.Len())
	}
}

func TestRunVersionChangedDuringRun(t *testing.T) {
	// 앞의 세 번은 v2, 실행 뒤의 확인은 v3
	target := versionServer(t, func(n int) string {
		if n > 3 {
			return "v3"
		}
		return "v2"
	})
	out := t.TempDir()
	got := invoke(append(runArgs(fakeHurl(t, passReport, "0", ""), out), "--target", target,
		"--version-path", "/healthz", "--version-header", "X-Demo-Version")...)
	result := readResult(t, out)
	if got.code != 3 || !strings.Contains(result, `"reason": "version_mismatch"`) || !strings.Contains(result, `"version_checked": false`) {
		t.Errorf("code = %d, result = %s", got.code, result)
	}
}

func TestRunRejectsVersionArgs(t *testing.T) {
	hurl := fakeHurl(t, passReport, "0", "")
	for name, extra := range map[string][]string{
		"path_only":   {"--version-path", "/healthz"},
		"header_only": {"--version-header", "X-V"},
		"wait_only":   {"--version-wait", "1s"},
		"bad_path":    {"--version-path", "healthz", "--version-header", "X-V"},
		"bad_run_id":  {"--run-id", "xyz"},
		"empty_id":    {"--run-id", ""},
	} {
		t.Run(name, func(t *testing.T) {
			if got := invoke(append(runArgs(hurl, t.TempDir()), extra...)...); got.code != 2 {
				t.Errorf("code = %d, stderr = %q", got.code, got.stderr)
			}
		})
	}
}
