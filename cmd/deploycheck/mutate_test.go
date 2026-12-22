package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bot-loop/deploy-check/demo"
	"github.com/bot-loop/deploy-check/mutate"
	"github.com/bot-loop/deploy-check/run"
)

// verdicts는 돌연변이 없는 첫 실행과 마지막 실행은 통과시키고 n번째 실행만 nth를 돌려준다.
// 나머지 돌연변이 실행은 실패(탐지)다.
func verdicts(n int, nth run.Verdict) mutate.Runner {
	calls, last := 0, len(demo.Mutations())+2
	return func(context.Context, run.Config) (run.Result, error) {
		calls++
		switch calls {
		case n:
			return run.Result{Verdict: nth}, nil
		case 1, last:
			return run.Result{Verdict: run.Pass}, nil
		}
		return run.Result{Verdict: run.Fail}, nil
	}
}

func TestMutateExitCodes(t *testing.T) {
	broken := func(err error) mutate.Runner {
		return func(context.Context, run.Config) (run.Result, error) { return run.Result{}, err }
	}
	for _, tc := range []struct {
		name    string
		runner  mutate.Runner
		code    int
		written bool
	}{
		{"all detected", verdicts(0, ""), exitPass, true},
		{"missed", verdicts(2, run.Pass), exitFail, true},
		{"undecidable", verdicts(2, run.Undecidable), exitUndecidable, true},
		{"baseline", verdicts(1, run.Fail), exitUndecidable, false},
		{"bad suite", broken(run.ErrInput), exitUsage, false},
		{"run error", broken(errors.New("no temp dir")), exitRecord, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out := filepath.Join(t.TempDir(), "measurements", "doc.md")
			var stdout, stderr bytes.Buffer
			code := measureCommand(context.Background(),
				[]string{"--suite", "s", "--out", out, "--note", "초안 기대값"}, &stdout, &stderr, tc.runner)
			if code != tc.code {
				t.Fatalf("code = %d, want %d (stderr %q)", code, tc.code, &stderr)
			}
			doc, err := os.ReadFile(out)
			if written := err == nil; written != tc.written {
				t.Fatalf("written = %v, want %v (%v)", written, tc.written, err)
			}
			if tc.written && (!strings.Contains(string(doc), "초안 기대값") || !strings.Contains(stdout.String(), "missed:")) {
				t.Fatalf("doc = %s, stdout = %q", doc, &stdout)
			}
		})
	}
}

func TestMutateWriteFailure(t *testing.T) {
	// 출력 경로가 디렉터리면 문서를 쓰지 못한다.
	var stdout, stderr bytes.Buffer
	code := measureCommand(context.Background(),
		[]string{"--suite", "s", "--out", t.TempDir(), "--note", "n"}, &stdout, &stderr, verdicts(0, ""))
	if code != exitRecord || stdout.Len() != 0 {
		t.Fatalf("code = %d, stdout = %q, stderr = %q", code, &stdout, &stderr)
	}
}

func TestMutateUsage(t *testing.T) {
	out := filepath.Join(t.TempDir(), "doc.md")
	full := []string{"--suite", "s", "--out", out, "--note", "n"}
	for name, args := range map[string][]string{
		"no suite":   {"--out", out, "--note", "n"},
		"no out":     {"--suite", "s", "--note", "n"},
		"no note":    {"--suite", "s", "--out", out},
		"blank note": {"--suite", "s", "--out", out, "--note", " "},
		"extra arg":  append(full, "x"),
		"bad flag":   append(full, "--nope"),
	} {
		t.Run(name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			code := measureCommand(context.Background(), args, &stdout, &stderr, func(context.Context, run.Config) (run.Result, error) {
				t.Error("runner called")
				return run.Result{}, nil
			})
			if code != exitUsage || stderr.Len() == 0 {
				t.Fatalf("code = %d, stderr = %q", code, &stderr)
			}
		})
	}
}

// dispatch로 들어온 mutate는 실제 run.Run을 쓴다. 없는 기대값 디렉터리는 실행 전에 거부한다.
func TestDispatchMutate(t *testing.T) {
	out := filepath.Join(t.TempDir(), "doc.md")
	var stdout, stderr bytes.Buffer
	code := dispatch(context.Background(),
		[]string{"mutate", "--suite", filepath.Join(t.TempDir(), "none"), "--out", out, "--note", "n"}, &stdout, &stderr)
	if code != exitUsage || !strings.Contains(stderr.String(), "suite") {
		t.Fatalf("code = %d, stderr = %q", code, &stderr)
	}
	if _, err := os.Stat(out); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("document written: %v", err)
	}
}
