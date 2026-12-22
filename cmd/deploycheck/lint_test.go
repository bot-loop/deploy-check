package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func invokeLint(args ...string) call {
	var stdout, stderr bytes.Buffer
	code := dispatch(context.Background(), append([]string{"lint"}, args...), &stdout, &stderr)
	return call{code, stdout.String(), stderr.String()}
}

func TestLintCommandExitCodes(t *testing.T) {
	got := invokeLint("--root", "../../run/testdata/suite")
	if got.code != exitPass || got.stdout != "" || got.stderr != "services: 2, violations: 0\n" {
		t.Fatalf("pass: %+v", got)
	}
	got = invokeLint("--root", "../../suite/testdata/violations/option")
	if got.code != exitFail || !strings.HasPrefix(got.stdout, "svc/skip.hurl:3: option: ") ||
		got.stderr != "services: 1, violations: 1\n" {
		t.Fatalf("violation: %+v", got)
	}
}

func TestLintCommandEmptyRoot(t *testing.T) {
	got := invokeLint("--root", t.TempDir())
	if got.code != exitUsage || !strings.Contains(got.stderr, "services: 0") {
		t.Fatalf("%+v", got)
	}
}

func TestLintCommandUsage(t *testing.T) {
	unreadable := t.TempDir()
	if err := os.Mkdir(filepath.Join(unreadable, "svc"), 0); err != nil {
		t.Fatal(err)
	}
	for name, args := range map[string][]string{
		"unknown flag":   {"--nope"},
		"extra argument": {"extra"},
		"missing root":   {"--root", filepath.Join(t.TempDir(), "none")},
		"read error":     {"--root", unreadable},
	} {
		if got := invokeLint(args...); got.code != exitUsage || got.stderr == "" {
			t.Errorf("%s: %+v", name, got)
		}
	}
}
