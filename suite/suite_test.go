package suite

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoad(t *testing.T) {
	dir := writeSuite(t, map[string]string{metaFile: validMeta, "b.hurl": validHurl, "a.hurl": validHurl})
	s, violations, err := Load(dir)
	if err != nil || len(violations) != 0 {
		t.Fatal(violations, err)
	}
	if s.Dir != dir || s.Meta != (Meta{"svc", "platform-team", "human"}) ||
		len(s.Files) != 2 || s.Files[0].Name != "a.hurl" || len(s.Files[1].Entries) != 1 {
		t.Fatalf("suite = %+v", s)
	}
	if _, _, err := Load(filepath.Join(dir, "none")); err == nil {
		t.Fatal("missing directory loaded")
	}
}

func TestDigestChangesWithContent(t *testing.T) {
	digest := func(files map[string]string) string {
		s, _, err := Load(writeSuite(t, files))
		if err != nil {
			t.Fatal(err)
		}
		return s.Digest
	}
	base := map[string]string{metaFile: validMeta, "a.hurl": validHurl}
	want := digest(base)
	if !strings.HasPrefix(want, "sha256:") || len(want) != len("sha256:")+64 || digest(base) != want {
		t.Fatalf("digest = %q", want)
	}
	for name, files := range map[string]map[string]string{
		"hurl content": {metaFile: validMeta, "a.hurl": validHurl + "# c\n"},
		"meta content": {metaFile: validMeta + "# c\n", "a.hurl": validHurl},
		"file name":    {metaFile: validMeta, "b.hurl": validHurl},
	} {
		if digest(files) == want {
			t.Errorf("%s: digest unchanged", name)
		}
	}
}

func TestLoadRejectsOtherEntries(t *testing.T) {
	dir := writeSuite(t, map[string]string{metaFile: validMeta, "a.hurl": validHurl})
	if err := os.Mkdir(filepath.Join(dir, "sub.hurl"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("a.hurl", filepath.Join(dir, "link.hurl")); err != nil {
		t.Fatal(err)
	}
	wantRules(t, lintDir(t, dir), "unexpected_file", "unexpected_file")
}

func TestLoadRejectsDirectoryName(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "Svc")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	s, violations, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	wantRules(t, violations, "name", "meta_missing")
	if s.Files != nil {
		t.Fatalf("files = %v", s.Files)
	}
}

func TestLintRootRejectsNonDirectories(t *testing.T) {
	dir := writeSuite(t, map[string]string{metaFile: validMeta, "a.hurl": validHurl})
	root := filepath.Dir(dir)
	if err := os.WriteFile(filepath.Join(root, "a.hurl"), []byte(validHurl), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("svc", filepath.Join(root, "linked")); err != nil {
		t.Fatal(err)
	}
	suites, violations, err := LintRoot(root)
	if err != nil || suites != 1 {
		t.Fatal(suites, err)
	}
	wantRules(t, violations, "unexpected_file", "unexpected_file")
}

func TestLintRootReadError(t *testing.T) {
	dir := writeSuite(t, map[string]string{metaFile: validMeta, "a.hurl": validHurl})
	root := filepath.Dir(dir)
	if err := os.Mkdir(filepath.Join(root, "locked"), 0); err != nil {
		t.Fatal(err)
	}
	suites, _, err := LintRoot(root)
	if err == nil || suites != 2 {
		t.Fatal(suites, err)
	}
}
