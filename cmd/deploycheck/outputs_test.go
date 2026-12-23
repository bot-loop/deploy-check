package main

import (
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	deployreport "github.com/bot-loop/deploy-check/report"
	"github.com/bot-loop/deploy-check/run"
	"github.com/bot-loop/deploy-check/suspects"
)

var allOutputs = []string{
	"compare.json", "notes.json", "notes.md", "report.json", "result.json", "spans.jsonl", "suspects.json",
}

// leftovers는 dir에 이전 실행의 출력을 모두 만든다.
func leftovers(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	for _, name := range allOutputs {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func assertRemoved(t *testing.T, dir string, removed ...string) {
	t.Helper()
	for _, name := range allOutputs {
		_, err := os.Stat(filepath.Join(dir, name))
		if slices.Contains(removed, name) != os.IsNotExist(err) {
			t.Errorf("%s: stat = %v, 지울 파일 %v", name, err, removed)
		}
	}
}

func TestRunArgumentErrorsRemoveOutputs(t *testing.T) {
	removed := []string{"notes.json", "notes.md", "result.json", "suspects.json"}
	for name, args := range map[string]func(out string) []string{
		"unknown_flag_before_out": func(out string) []string { return []string{"--nope", "--out", out} },
		"bool_flag_before_out":    func(out string) []string { return []string{"--nope", "--result-line", "--out", out} },
		"bad_value_before_out":    func(out string) []string { return []string{"--timeout", "x", "--out=" + out} },
		"argument_before_out":     func(out string) []string { return []string{"extra", "-out", out} },
		"missing_required":        func(out string) []string { return []string{"--out", out} },
		"out_as_flag_value": func(out string) []string {
			return []string{"--out", out, "--suite", "--out=elsewhere", "extra"}
		},
		"after_terminator": func(out string) []string { return []string{"--out", out, "--", "--out", "elsewhere"} },
	} {
		t.Run(name, func(t *testing.T) {
			out := t.TempDir()
			leftovers(t, out)
			if got := invoke(args(out)...); got.code != exitUsage {
				t.Errorf("code = %d, stderr = %s", got.code, got.stderr)
			}
			assertRemoved(t, out, removed...)
		})
	}
}

// 지우지 못하면 인자 오류보다 앞선다.
func TestArgumentErrorCannotRemove(t *testing.T) {
	for command, name := range map[string]string{"run": "suspects.json", "report": "report.json"} {
		out := t.TempDir()
		if err := os.MkdirAll(filepath.Join(out, name, "keep"), 0o700); err != nil {
			t.Fatal(err)
		}
		if code, _, stderr := runDispatch([]string{command, "--out", out, "extra"}); code != exitRecord {
			t.Errorf("%s: code = %d, stderr = %q", command, code, stderr)
		}
	}
}

func TestHandleArgumentErrorCannotRemove(t *testing.T) {
	blocked := t.TempDir()
	if err := os.MkdirAll(filepath.Join(blocked, "demo", suspectsFile, "keep"), 0o700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for name, args := range map[string][]string{
		"remove": {"--rules", "../../targets/testdata/rules.yaml", "--out", blocked},
		"list":   {"--out", file},
	} {
		if code, _, stderr := runDispatch(append([]string{"handle", "extra"}, args...)); code != exitRecord {
			t.Errorf("%s: code = %d, stderr = %q", name, code, stderr)
		}
	}
}

func TestReportArgumentErrorsRemoveReport(t *testing.T) {
	for name, args := range map[string]func(out string) []string{
		"unknown_flag_before_out": func(out string) []string { return []string{"--nope", "--out", out} },
		"argument_before_out":     func(out string) []string { return []string{"extra", "--out", out} },
		"bad_bool":                func(out string) []string { return []string{"--out", out, "--require-compare=x"} },
	} {
		t.Run(name, func(t *testing.T) {
			out := t.TempDir()
			leftovers(t, out)
			if code, _, stderr := runDispatch(append([]string{"report"}, args(out)...)); code != exitUsage {
				t.Errorf("code = %d, stderr = %q", code, stderr)
			}
			assertRemoved(t, out, "report.json")
		})
	}
}

// 지울 것과 읽을 것이 정상이어도 뒤에 모르는 플래그가 있으면 통과 보고를 쓰지 않는다.
func TestReportUnknownFlagAfterOutWritesNoReport(t *testing.T) {
	out := t.TempDir()
	if got := invoke(runArgs(fakeHurl(t, passReport, "0", ""), out)...); got.code != exitPass {
		t.Fatalf("%+v", got)
	}
	// 플래그가 맞으면 같은 디렉터리에서 통과 보고가 남는다.
	if code, stdout, stderr := runDispatch([]string{"report", "--out", out}); code != exitPass {
		t.Fatalf("code = %d, stdout = %q, stderr = %q", code, stdout, stderr)
	}
	if code, stdout, stderr := runDispatch([]string{"report", "--out", out, "--requir-compare"}); code != exitUsage {
		t.Errorf("code = %d, stdout = %q, stderr = %q", code, stdout, stderr)
	}
	if _, err := os.Stat(filepath.Join(out, "report.json")); !os.IsNotExist(err) {
		t.Errorf("report.json: stat = %v", err)
	}
}

// 필수 플래그를 모두 채워도 뒤에 모르는 플래그가 있으면 task를 읽는 단계로 가지 않는다.
func TestHandleUnknownFlagAfterRequiredStops(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing.json")
	code, _, stderr := runDispatch([]string{
		"handle", "--task", missing, "--event", missing, "--rules", "../../targets/testdata/rules.yaml",
		"--image", "x", "--out", t.TempDir(), "--nope",
	})
	// 다음 단계의 오류는 "deploycheck: "로 시작한다. 플래그 오류만 있어야 한다.
	if code != exitUsage || !strings.Contains(stderr, "-nope") || strings.Contains(stderr, "deploycheck: ") {
		t.Errorf("code = %d, stderr = %q", code, stderr)
	}
}

func TestHelpKeepsOutputs(t *testing.T) {
	for _, command := range []string{"run", "report", "handle"} {
		out := t.TempDir()
		leftovers(t, out)
		leftovers(t, filepath.Join(out, "demo"))
		if code, _, _ := runDispatch([]string{command, "--out", out, "-h"}); code != exitUsage {
			t.Errorf("%s: code = %d", command, code)
		}
		assertRemoved(t, out)
		assertRemoved(t, filepath.Join(out, "demo"))
	}
}

func TestHandleArgumentErrorsRemoveOutputs(t *testing.T) {
	const rules = "../../targets/testdata/rules.yaml"
	bad := filepath.Join(t.TempDir(), "bad.yaml")
	if err := os.WriteFile(bad, []byte("nope: 1"), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, args := range map[string][]string{
		"unknown_flag":     {"--nope", "--rules", rules},
		"argument":         {"extra", "--rules", rules},
		"missing_required": {"--rules", rules},
		"no_rules":         {"--task", "x", "--event", "x", "--image", "x"},
		"bad_rules":        {"--task", "x", "--event", "x", "--image", "x", "--rules", bad},
	} {
		t.Run(name, func(t *testing.T) {
			out := t.TempDir()
			demo, mine := filepath.Join(out, "demo"), filepath.Join(out, "mine")
			leftovers(t, demo)
			// handle이 만든 디렉터리가 아니면 규칙 없이는 건드리지 않는다.
			leftovers(t, mine)
			if err := os.Remove(filepath.Join(mine, "spans.jsonl")); err != nil {
				t.Fatal(err)
			}
			if code, _, stderr := runDispatch(append(append([]string{"handle"}, args...), "--out", out)); code != exitUsage {
				t.Errorf("code = %d, stderr = %q", code, stderr)
			}
			assertRemoved(t, demo, "result.json", "suspects.json")
			assertRemoved(t, mine, "spans.jsonl")
		})
	}
}

func TestFlagValueDefault(t *testing.T) {
	fs := flag.NewFlagSet("x", flag.ContinueOnError)
	fs.String("out", "out", "")
	for _, args := range [][]string{nil, {"--out"}, {"out", "elsewhere"}} {
		if got := flagValue(fs, args, "out"); got != "out" {
			t.Errorf("%q: %q", args, got)
		}
	}
}

// 실패한 뒤 같은 버전이 통과하면 앞선 실패의 알림 대상이 보고에 섞이지 않는다.
func TestPassAfterFailReportsNoSuspects(t *testing.T) {
	out := t.TempDir()
	build := func(want run.Verdict) deployreport.Report {
		t.Helper()
		code, stdout, stderr := runDispatch([]string{"report", "--out", out})
		data, err := os.ReadFile(filepath.Join(out, "report.json"))
		if err != nil {
			t.Fatalf("code = %d, stdout = %q, stderr = %q, err = %v", code, stdout, stderr, err)
		}
		var r deployreport.Report
		if err := json.Unmarshal(data, &r); err != nil || r.Verdict != want {
			t.Fatalf("report = %s, err = %v", data, err)
		}
		return r
	}

	if got := invoke(runArgs(fakeHurl(t, failReport, "4", ""), out)...); got.code != exitFail {
		t.Fatalf("%+v", got)
	}
	pending, err := run.PrepareJSON(out, suspectsFile, suspects.Report{SchemaVersion: 1, Service: "pass", TargetVersion: "v2"})
	if err != nil {
		t.Fatal(err)
	}
	if err := pending.Commit(); err != nil {
		t.Fatal(err)
	}
	if r := build(run.Fail); r.Suspects == nil {
		t.Fatal("실패한 보고에 suspects가 없음")
	}

	if got := invoke(runArgs(fakeHurl(t, passReport, "0", ""), out)...); got.code != exitPass {
		t.Fatalf("%+v", got)
	}
	if r := build(run.Pass); r.Suspects != nil {
		t.Errorf("suspects = %+v", r.Suspects)
	}
}
