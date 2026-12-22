package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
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
