package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	testAdminURL = "postgres://dc_admin@127.0.0.1:1/postgres?sslmode=disable"
	testRunURL   = "postgres://dc_run@127.0.0.1:1/postgres?sslmode=disable"
)

func isolated(t *testing.T, env map[string]string, args ...string) call {
	t.Helper()
	t.Setenv(adminURLEnv, env[adminURLEnv])
	t.Setenv(runURLEnv, env[runURLEnv])
	var stdout, stderr bytes.Buffer
	code := dispatch(context.Background(), append([]string{"isolated"}, args...), &stdout, &stderr)
	return call{code, stdout.String(), stderr.String()}
}

var testEnv = map[string]string{adminURLEnv: testAdminURL, runURLEnv: testRunURL}

func isolatedArgs(out string, extra ...string) []string {
	args := append([]string{"--suite", passSuite, "--db-template", "demo_template", "--out", out}, recordArgs...)
	return append(args, extra...)
}

// 관리 접속에 실패한 실행도 결과와 span을 남긴다.
func TestIsolatedCommandRecordsCreateFailure(t *testing.T) {
	out := t.TempDir()
	got := isolated(t, testEnv, isolatedArgs(out, "--", "demo", "--addr", "127.0.0.1:0")...)
	if got.code != exitUndecidable || !strings.Contains(got.stdout, "verdict: undecidable (db_create)") {
		t.Fatalf("code = %d, stdout = %q, stderr = %q", got.code, got.stdout, got.stderr)
	}
	spans := readSpans(t, out)
	for _, want := range []string{`"bot.deploy_check.reason":"db_create"`, `"bot.deploy_check.kind":"expect"`, `"bot.task_key":"pass@v2"`} {
		if len(spans) != 1 || !strings.Contains(spans[0], want) {
			t.Errorf("spans = %v, want %s", spans, want)
		}
	}
	if result := readResult(t, out); !strings.Contains(result, `"target_version": "v2"`) || !strings.Contains(result, `"run_id"`) {
		t.Errorf("result = %s", result)
	}
}

func TestIsolatedCommandUsage(t *testing.T) {
	program := []string{"--", "demo"}
	for name, tc := range map[string]struct {
		env  map[string]string
		args []string
	}{
		"no separator":   {testEnv, []string{"demo"}},
		"no program":     {testEnv, []string{"--"}},
		"stray argument": {testEnv, append([]string{"demo"}, program...)},
		"long timeout":   {testEnv, append([]string{"--timeout", "31m"}, program...)},
		"template":       {testEnv, append([]string{"--db-template", "Demo"}, program...)},
		"no admin url":   {map[string]string{runURLEnv: testRunURL}, program},
		"no run url":     {map[string]string{adminURLEnv: testAdminURL}, program},
		"same account":   {map[string]string{adminURLEnv: testAdminURL, runURLEnv: testAdminURL}, program},
		"customer data":  {testEnv, append([]string{"--data-scope", "customer"}, program...)},
	} {
		t.Run(name, func(t *testing.T) {
			out := t.TempDir()
			old := filepath.Join(out, "result.json")
			if err := os.WriteFile(old, []byte("old"), 0o600); err != nil {
				t.Fatal(err)
			}
			got := isolated(t, tc.env, isolatedArgs(out, tc.args...)...)
			if got.code != exitUsage || got.stdout != "" {
				t.Errorf("code = %d, stdout = %q, stderr = %q", got.code, got.stdout, got.stderr)
			}
			for _, path := range []string{old, filepath.Join(out, "spans.jsonl")} {
				if _, err := os.Stat(path); !os.IsNotExist(err) {
					t.Errorf("%s exists: %v", path, err)
				}
			}
		})
	}
}
