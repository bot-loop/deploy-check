package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/bot-loop/deploy-check/isolate"
	deployreport "github.com/bot-loop/deploy-check/report"
	"github.com/bot-loop/deploy-check/run"
	"github.com/bot-loop/deploy-check/suspects"
)

var allOutputs = []string{
	"compare.json", "notes.json", "notes.md", "report.json", "result.json", "spans.jsonl", "suspects.json",
}

// runOutputs는 result.json을 새로 쓰는 명령이 시작할 때 지우는 파일이다.
var runOutputs = []string{"notes.json", "notes.md", "report.json", "result.json", "suspects.json"}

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
			assertRemoved(t, out, runOutputs...)
		})
	}
}

func TestJobArgumentErrorsRemoveOutputs(t *testing.T) {
	t.Setenv("KUBERNETES_SERVICE_HOST", "")
	requests := 0
	// 인자 오류만 빼면 Job을 만들 수 있는 인자라, 검사를 건너뛰면 요청이 생긴다.
	valid := append(jobArgs(jobServer(t, &requests), "unused"), "--context", "c")
	for name, args := range map[string]func(out string) []string{
		"unknown_flag_before_out": func(out string) []string { return []string{"--nope", "--out", out} },
		"unknown_flag_after_out":  func(out string) []string { return []string{"--out", out, "--nope"} },
		"bad_value_before_out":    func(out string) []string { return []string{"--timeout", "x", "--out=" + out} },
		"argument_before_out":     func(out string) []string { return []string{"extra", "--out", out} },
		"argument_after_out":      func(out string) []string { return []string{"--out", out, "extra"} },
	} {
		t.Run(name, func(t *testing.T) {
			out := t.TempDir()
			leftovers(t, out)
			if got := invokeJob(slices.Concat(valid, args(out))...); got.code != exitUsage || requests != 0 {
				t.Errorf("code = %d, requests = %d, stderr = %q", got.code, requests, got.stderr)
			}
			assertRemoved(t, out, runOutputs...)
		})
	}
}

func TestIsolatedArgumentErrorsRemoveOutputs(t *testing.T) {
	// 프로그램의 --out은 deploycheck의 플래그가 아니라 지우지 않는다.
	program := t.TempDir()
	leftovers(t, program)
	getenv := func(k string) string { return testEnv[k] }
	for name, args := range map[string]func(out string) []string{
		"unknown_flag_before_out": func(out string) []string { return []string{"--nope", "--out", out} },
		"unknown_flag_after_out":  func(out string) []string { return []string{"--out", out, "--nope"} },
		"bad_value_before_out":    func(out string) []string { return []string{"--timeout", "x", "--out=" + out} },
		"argument_before_out":     func(out string) []string { return []string{"extra", "--out", out} },
		"argument_after_out":      func(out string) []string { return []string{"--out", out, "extra"} },
	} {
		t.Run(name, func(t *testing.T) {
			out := t.TempDir()
			leftovers(t, out)
			var stdout, stderr bytes.Buffer
			ran := false
			runner := func(context.Context, isolate.Config) (run.Result, error) {
				ran = true
				return run.Result{}, nil
			}
			full := slices.Concat(isolatedArgs("unused"), args(out), []string{"--", "demo", "--out", program})
			if code := isolateCommand(context.Background(), full, getenv, &stdout, &stderr, runner); code != exitUsage || ran {
				t.Errorf("code = %d, ran = %t, stderr = %q", code, ran, stderr.String())
			}
			assertRemoved(t, out, runOutputs...)
			assertRemoved(t, program)
		})
	}
}

// --를 빠뜨리면 프로그램의 --out이 아니라 deploycheck의 --out을 지운다.
func TestIsolatedMissingSeparatorKeepsProgramOutputs(t *testing.T) {
	out, program := t.TempDir(), t.TempDir()
	leftovers(t, out)
	leftovers(t, program)
	if got := isolated(t, testEnv, isolatedArgs(out, "demo", "--out", program)...); got.code != exitUsage {
		t.Errorf("code = %d, stderr = %q", got.code, got.stderr)
	}
	assertRemoved(t, out, runOutputs...)
	assertRemoved(t, program)
}

func TestIsolatedUnknownFlagWithoutSeparatorRemovesOutputs(t *testing.T) {
	out := t.TempDir()
	leftovers(t, out)
	if got := isolated(t, testEnv, "--nope", "--out", out); got.code != exitUsage {
		t.Errorf("code = %d, stderr = %q", got.code, got.stderr)
	}
	assertRemoved(t, out, runOutputs...)
}

// 앞 파일을 지우지 못해도 뒤 파일을 지우고 오류를 모두 돌려준다.
func TestRemoveOutputsContinuesAfterFailure(t *testing.T) {
	dir := t.TempDir()
	leftovers(t, dir)
	for _, name := range []string{"blocked-1", "blocked-2"} {
		if err := os.MkdirAll(filepath.Join(dir, name, "keep"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	err := removeOutputs(dir, "blocked-1", "suspects.json", "blocked-2", "report.json")
	if err == nil || !strings.Contains(err.Error(), "blocked-1") || !strings.Contains(err.Error(), "blocked-2") {
		t.Errorf("err = %v", err)
	}
	assertRemoved(t, dir, "suspects.json", "report.json")
}

// 실패한 앞 실행의 출력이 있어도 이번 결과로 바로 report를 만들 수 있다.
func TestRunCommandsRemovePreviousOutputs(t *testing.T) {
	t.Setenv("KUBERNETES_SERVICE_HOST", "")
	requests := 0
	kubeconfig := jobServer(t, &requests)
	for name, tc := range map[string]struct {
		invoke func(out string) call
		code   int
	}{
		"run": {func(out string) call {
			return invoke(runArgs(fakeHurl(t, passReport, "0", ""), out)...)
		}, exitPass},
		"job": {func(out string) call {
			return invokeJob(append(jobArgs(kubeconfig, out), "--context", "c")...)
		}, exitUndecidable},
		"isolated": {func(out string) call {
			var stdout, stderr bytes.Buffer
			getenv := func(k string) string { return testEnv[k] }
			passed := func(context.Context, isolate.Config) (run.Result, error) {
				return run.Result{
					SchemaVersion: 1, Service: "pass", Verdict: run.Pass, SuiteDigest: "sha256:0", ExpectedSource: "human",
				}, nil
			}
			code := isolateCommand(context.Background(), isolatedArgs(out, "--", "demo"), getenv, &stdout, &stderr, passed)
			return call{code, stdout.String(), stderr.String()}
		}, exitPass},
	} {
		t.Run(name, func(t *testing.T) {
			out := t.TempDir()
			leftovers(t, out)
			// 이번 실행보다 먼저 만들 수 있는 두 파일은 남는다. 내용이 "{}"라 report와 기록을 막으므로 치운다.
			for _, kept := range []string{"compare.json", "spans.jsonl"} {
				if err := os.Remove(filepath.Join(out, kept)); err != nil {
					t.Fatal(err)
				}
			}
			if got := tc.invoke(out); got.code != tc.code {
				t.Fatalf("%+v", got)
			}
			if result := readResult(t, out); !strings.Contains(result, `"target_version": "v2"`) {
				t.Errorf("result = %s", result)
			}
			for _, stale := range runOutputs {
				if _, err := os.Stat(filepath.Join(out, stale)); !os.IsNotExist(err) && stale != "result.json" {
					t.Errorf("%s: stat = %v", stale, err)
				}
			}
			if code, stdout, stderr := runDispatch([]string{"report", "--out", out}); code != tc.code {
				t.Errorf("report: code = %d, stdout = %q, stderr = %q", code, stdout, stderr)
			}
		})
	}
}

// 어느 파일을 지우지 못해도 나머지를 지우고 종료 코드 4로 끝난다.
func TestCannotRemoveOneOutputRemovesRest(t *testing.T) {
	for _, command := range []string{"run", "job", "isolated", "handle"} {
		for _, blocked := range runOutputs {
			t.Run(command+"/"+blocked, func(t *testing.T) {
				out := t.TempDir()
				dir, args := out, []string{command, "--out", out}
				if command == "handle" {
					dir, args = filepath.Join(out, "demo"), append(args, "--rules", "../../targets/testdata/rules.yaml")
				}
				leftovers(t, dir)
				path := filepath.Join(dir, blocked)
				if err := os.Remove(path); err != nil {
					t.Fatal(err)
				}
				// 비어 있지 않은 디렉터리는 지우지 못한다.
				if err := os.MkdirAll(filepath.Join(path, "keep"), 0o700); err != nil {
					t.Fatal(err)
				}
				if code, _, stderr := runDispatch(args); code != exitRecord || !strings.Contains(stderr, path) {
					t.Errorf("code = %d, stderr = %q", code, stderr)
				}
				rest := slices.DeleteFunc(slices.Clone(runOutputs), func(name string) bool { return name == blocked })
				assertRemoved(t, dir, rest...)
			})
		}
	}
}

// 한 서비스의 출력을 지우지 못해도 뒤 서비스의 이전 출력을 지운다.
func TestHandleRemovesRemainingServices(t *testing.T) {
	out := t.TempDir()
	demo, orders := filepath.Join(out, "demo"), filepath.Join(out, "orders")
	if err := os.MkdirAll(filepath.Join(demo, "result.json", "keep"), 0o700); err != nil {
		t.Fatal(err)
	}
	leftovers(t, orders)
	code, _, stderr := runDispatch([]string{"handle", "--rules", "../../targets/testdata/rules.yaml", "--out", out})
	if code != exitRecord || !strings.Contains(stderr, filepath.Join(demo, "result.json")) {
		t.Errorf("code = %d, stderr = %q", code, stderr)
	}
	assertRemoved(t, orders, runOutputs...)
}

// 지우지 못하면 인자 오류보다 앞선다.
func TestArgumentErrorCannotRemove(t *testing.T) {
	for command, name := range map[string]string{
		"run": "suspects.json", "job": "suspects.json", "isolated": "suspects.json", "report": "report.json",
	} {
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
	for _, command := range []string{"run", "job", "isolated", "report", "handle"} {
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
			assertRemoved(t, demo, runOutputs...)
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
