package guard

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

type repo struct {
	t   *testing.T
	dir string
}

func newRepo(t *testing.T) repo {
	t.Helper()
	// 개발자의 git 설정이 결과를 바꾸지 않게 한다.
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	for _, role := range []string{"AUTHOR", "COMMITTER"} {
		t.Setenv("GIT_"+role+"_NAME", "test")
		t.Setenv("GIT_"+role+"_EMAIL", "test@example.invalid")
	}
	r := repo{t, t.TempDir()}
	r.git("init", "-q", "-b", "main")
	return r
}

func (r repo) git(args ...string) string {
	r.t.Helper()
	out, err := exec.Command("git", append([]string{"-C", r.dir}, args...)...).CombinedOutput()
	if err != nil {
		r.t.Fatalf("git %v: %v: %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// commit은 files를 쓰고(빈 문자열이면 삭제) 커밋 SHA를 돌려준다.
func (r repo) commit(files map[string]string) string {
	r.t.Helper()
	for name, content := range files {
		full := filepath.Join(r.dir, name)
		if content == "" {
			if err := os.Remove(full); err != nil {
				r.t.Fatal(err)
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			r.t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
			r.t.Fatal(err)
		}
	}
	r.git("add", "-A")
	r.git("commit", "-q", "--allow-empty", "-m", "c")
	return r.git("rev-parse", "HEAD")
}

func TestChangedFiles(t *testing.T) {
	r := newRepo(t)
	r.commit(map[string]string{"expect/a/x.hurl": "old\n", "expect/a/y.hurl": "gone\n", "expect/keep": "k\n"})
	r.git("switch", "-q", "-c", "pr")
	head := r.commit(map[string]string{
		"expect/a/x.hurl": "new\n", "expect/a/y.hurl": "", "expect/a/z w.hurl": "added\n",
		"other/expect/q": "q\n", "expected.txt": "e\n",
	})
	// base가 앞서 나간 변경은 PR의 변경이 아니다.
	r.git("switch", "-q", "main")
	r.commit(map[string]string{"expect/a/base-only.hurl": "b\n"})

	got, err := ChangedFiles(context.Background(), r.dir, "HEAD", head, "expect/")
	want := []FileChange{
		{Path: "expect/a/x.hurl", Before: []byte("old\n"), After: []byte("new\n")},
		{Path: "expect/a/y.hurl", Before: []byte("gone\n")},
		{Path: "expect/a/z w.hurl", After: []byte("added\n")},
	}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("changes = %q, err = %v", got, err)
	}
}

func TestChangedFilesRenameOut(t *testing.T) {
	r := newRepo(t)
	const body = "GET {{base_url}}/items/999\nHTTP 404\n"
	base := r.commit(map[string]string{"expect/a/x.hurl": body})
	head := r.commit(map[string]string{"expect/a/x.hurl": "", "attic/x.hurl": body})

	got, err := ChangedFiles(context.Background(), r.dir, base, head, "expect")
	want := []FileChange{{Path: "expect/a/x.hurl", Before: []byte(body)}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("changes = %q, err = %v", got, err)
	}
}

func TestChangedFilesRootReplaced(t *testing.T) {
	r := newRepo(t)
	base := r.commit(map[string]string{"a": "a\n"})
	head := r.commit(map[string]string{"expect": "not a directory\n"})
	got, err := ChangedFiles(context.Background(), r.dir, base, head, "expect")
	if err != nil || len(got) != 1 || got[0].Path != "expect" {
		t.Fatalf("changes = %q, err = %v", got, err)
	}
}

func TestChangedFilesErrors(t *testing.T) {
	r := newRepo(t)
	base := r.commit(map[string]string{"a": "a\n"})
	for name, c := range map[string][2]string{
		"missing head": {testHead, "expect"},
		"root is repo": {base, "."},
		"root outside": {base, "../expect"},
		"root abs":     {base, "/expect"},
	} {
		if got, err := ChangedFiles(context.Background(), r.dir, base, c[0], c[1]); err == nil {
			t.Errorf("%s: changes = %q, want error", name, got)
		}
	}
	if got, err := ChangedFiles(context.Background(), r.dir, base, base, "expect"); err != nil || got != nil {
		t.Errorf("same commit: %q, %v", got, err)
	}
}
