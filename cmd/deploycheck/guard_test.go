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
	"syscall"
	"testing"
)

// guardRepo는 base에 없던 changed를 head에서 더한 저장소를 만든다.
func guardRepo(t *testing.T, changed string) string {
	t.Helper()
	return guardRepoChange(t, changed, "", "GET {{base_url}}/a\nHTTP *\n")
}

// guardRepoChange는 base 커밋 위에 head 커밋을 둔 저장소로 옮겨 가고 head SHA를 돌려준다.
// before가 비면 base에 파일이 없다. HEAD는 CI처럼 base를 가리킨다.
func guardRepoChange(t *testing.T, changed, before, after string) string {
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
	write := func(content string) {
		if err := os.MkdirAll(filepath.Dir(changed), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(changed, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	git("init", "-q", "-b", "main")
	if before != "" {
		write(before)
		git("add", "-A")
	}
	git("commit", "-q", "--allow-empty", "-m", "base")
	git("switch", "-q", "-c", "pr")
	write(after)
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

func TestAppendFileMode(t *testing.T) {
	// umask가 권한 비트를 가리지 않게 한다.
	old := syscall.Umask(0)
	t.Cleanup(func() { syscall.Umask(old) })
	path := filepath.Join(t.TempDir(), "summary.md")
	if err := appendFile(path, "x"); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0o600 {
		t.Errorf("mode = %o, want 600", got)
	}
}

// CI의 요약 파일에는 앞 단계가 쓴 내용이 있을 수 있다.
func TestAppendFileKeepsContent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "summary.md")
	if err := os.WriteFile(path, []byte("previous step\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, content := range []string{"a\n", "b\n"} {
		if err := appendFile(path, content); err != nil {
			t.Fatal(err)
		}
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "previous step\na\nb\n" {
		t.Errorf("data = %q, err = %v", data, err)
	}
}

func TestGuardCommandNeutralizesWeakening(t *testing.T) {
	const kept = "GET {{base_url}}/a\nHTTP 200\n[Asserts]\njsonpath \"$.a\" == 1\n"
	head := guardRepoChange(t, "expect/demo/a.hurl", kept+"jsonpath \"$.b\" == \"##[error]x\"\n", kept)
	guardAPI(t, head, approvedLabels, http.StatusOK)
	got := invokeGuard(head)
	if got.code != exitPass || !strings.Contains(got.stdout, `weakened: assert_removed "expect/demo/a.hurl":5 `) ||
		!strings.Contains(got.stdout, "## [error]x") || strings.Contains(got.stdout, "##[") {
		t.Fatalf("%+v", got)
	}
}

func TestGuardCommandNeutralizesError(t *testing.T) {
	got := invokeGuard(strings.Repeat("2", 40), "##[error]x")
	if got.code != exitUsage || !strings.Contains(got.stderr, "## [error]x") || strings.Contains(got.stderr, "##[") {
		t.Fatalf("%+v", got)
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
