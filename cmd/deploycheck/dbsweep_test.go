package main

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

func sweep(t *testing.T, adminURL string, args ...string) call {
	t.Helper()
	t.Setenv(adminURLEnv, adminURL)
	var stdout, stderr bytes.Buffer
	code := dispatch(context.Background(), append([]string{"db-sweep"}, args...), &stdout, &stderr)
	return call{code, stdout.String(), stderr.String()}
}

func TestDBSweepRejectsShortAge(t *testing.T) {
	got := sweep(t, testAdminURL, "--older-than", "59m")
	if got.code != exitUsage || !strings.Contains(got.stderr, "at least 1h") {
		t.Errorf("code = %d, stderr = %q", got.code, got.stderr)
	}
}

func TestDBSweepErrors(t *testing.T) {
	if got := sweep(t, ""); got.code != exitUsage {
		t.Errorf("no url: code = %d, stderr = %q", got.code, got.stderr)
	}
	if got := sweep(t, testAdminURL, "x"); got.code != exitUsage {
		t.Errorf("extra argument: code = %d", got.code)
	}
	got := sweep(t, testAdminURL)
	if got.code != exitRecord || got.stderr != "deploycheck: 관리 접속 실패\n" {
		t.Errorf("unreachable: code = %d, stderr = %q", got.code, got.stderr)
	}
}
