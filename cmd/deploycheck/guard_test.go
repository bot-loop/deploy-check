package main

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

// guardRepo는 base 커밋 위에 head 커밋을 둔 저장소로 옮겨 가고 head SHA를 돌려준다.
// HEAD는 CI처럼 base를 가리킨다.
func guardRepo(t *testing.T, changed string) string {
	t.Helper()
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	for _, role := range []string{"AUTHOR", "COMMITTER"} {
		t.Setenv("GIT_"+role+"_NAME", "test")
		t.Setenv("GIT_"+role+"_EMAIL", "test@example.invalid")
	}
	t.Chdir(t.TempDir())
	git := func(args ...string) string {
		out, err := exec.Command("git", args...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "-q", "-b", "main")
	git("commit", "-q", "--allow-empty", "-m", "base")
	git("switch", "-q", "-c", "pr")
	if err := os.MkdirAll(filepath.Dir(changed), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(changed, []byte("GET {{base_url}}/a\nHTTP *\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git("add", "-A")
	git("commit", "-q", "-m", "head")
	head := git("rev-parse", "HEAD")
	git("switch", "-q", "main")
	return head
}

// guardAPI는 GitHub API를 흉내 내고 받은 요청 수를 센다.
func guardAPI(t *testing.T, head, labels string, status int) *atomic.Int32 {
	t.Helper()
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(status)
		switch {
		case strings.HasSuffix(r.URL.Path, "/pulls/7"):
			_, _ = fmt.Fprintf(w, `{"number":7,"user":{"login":"writer"},"head":{"sha":%q,"ref":"pr","repo":{"full_name":"o/r"}},"labels":%s}`, head, labels)
		case strings.HasSuffix(r.URL.Path, "/events"):
			_, _ = fmt.Fprint(w, `[{"id":1,"event":"labeled","label":{"name":"기대값-승인"},"actor":{"login":"owner","type":"User"},"created_at":"2026-01-02T03:04:06Z"}]`)
		default:
			_, _ = fmt.Fprintf(w, `[{"after":%q,"timestamp":"2026-01-02T03:04:05Z","actor":{"login":"writer"}}]`, head)
		}
	}))
	t.Cleanup(server.Close)
	t.Setenv("GITHUB_API_URL", server.URL)
	t.Setenv("GITHUB_TOKEN", "test-token")
	return &calls
}

func invokeGuard(head string, extra ...string) call {
	var stdout, stderr bytes.Buffer
	args := append([]string{"expect-guard", "--repo", "o/r", "--pr", "7", "--head", head}, extra...)
	code := dispatch(context.Background(), args, &stdout, &stderr)
	return call{code, stdout.String(), stderr.String()}
}

const approvedLabels = `[{"name":"기대값-승인"}]`

func TestGuardCommandNoExpectChange(t *testing.T) {
	head := guardRepo(t, "docs/a.md")
	calls := guardAPI(t, head, `[]`, http.StatusOK)
	got := invokeGuard(head)
	if got.code != exitPass || calls.Load() != 0 {
		t.Fatalf("calls = %d, %+v", calls.Load(), got)
	}
}

func TestGuardCommandApproval(t *testing.T) {
	for name, c := range map[string]struct {
		labels string
		code   int
		result string
	}{
		"approved":     {approvedLabels, exitPass, "결과: 승인됨"},
		"not approved": {`[]`, exitFail, "결과: 승인 없음"},
	} {
		t.Run(name, func(t *testing.T) {
			head := guardRepo(t, "expect/demo/##[error]a.hurl")
			guardAPI(t, head, c.labels, http.StatusOK)
			summary := filepath.Join(t.TempDir(), "summary.md")
			got := invokeGuard(head, "--summary", summary)
			if got.code != c.code || !strings.Contains(got.stdout, "changed: ") ||
				strings.Contains(got.stdout+got.stderr, "##[") {
				t.Fatalf("%+v", got)
			}
			if c.code == exitFail && !strings.Contains(got.stderr, "떼고 다시 달 것") {
				t.Fatalf("stderr = %q", got.stderr)
			}
			data, err := os.ReadFile(summary)
			if err != nil || !strings.Contains(string(data), c.result) {
				t.Fatalf("summary = %q, err = %v", data, err)
			}
		})
	}
}

func TestGuardCommandAPIError(t *testing.T) {
	head := guardRepo(t, "expect/demo/a.hurl")
	guardAPI(t, head, approvedLabels, http.StatusForbidden)
	if got := invokeGuard(head); got.code != exitUndecidable || strings.Contains(got.stdout, "approved by") {
		t.Fatalf("%+v", got)
	}
}

func TestGuardCommandErrors(t *testing.T) {
	head := guardRepo(t, "expect/demo/a.hurl")
	guardAPI(t, head, approvedLabels, http.StatusOK)
	missing := strings.Repeat("2", 40)
	for name, c := range map[string]struct {
		got  call
		code int
	}{
		"missing commit":   {invokeGuard(missing), exitUndecidable},
		"summary failure":  {invokeGuard(head, "--summary", t.TempDir()), exitRecord},
		"short head":       {invokeGuard("abc"), exitUsage},
		"bad repo":         {invokeGuard(head, "--repo", "o/r/x"), exitUsage},
		"bad pr":           {invokeGuard(head, "--pr", "0"), exitUsage},
		"extra argument":   {invokeGuard(head, "extra"), exitUsage},
		"unknown flag":     {invokeGuard(head, "--nope"), exitUsage},
		"--head not given": {invokeGuard(""), exitUsage},
	} {
		if c.got.code != c.code || c.got.stderr == "" {
			t.Errorf("%s: %+v, want code %d", name, c.got, c.code)
		}
	}
	t.Setenv("GITHUB_API_URL", "nope")
	if got := invokeGuard(head); got.code != exitUsage {
		t.Errorf("bad api url: %+v", got)
	}
	t.Setenv("GITHUB_TOKEN", "")
	if got := invokeGuard(head); got.code != exitUsage {
		t.Errorf("no token: %+v", got)
	}
}
