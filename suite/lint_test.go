package suite

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const validMeta = "service: svc\nowner: platform-team\nexpected_source: human\n"

const validHurl = "GET {{base_url}}/items/999\nHTTP 404\n"

// writeSuite는 임시 폴더에 svc 세트를 만든다. files의 키는 파일 이름이다.
func writeSuite(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "svc")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// lintDir은 Load와 Lint의 위반을 모두 돌려준다.
func lintDir(t *testing.T, dir string) []Violation {
	t.Helper()
	s, violations, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	return append(violations, s.Lint()...)
}

func lintHurl(t *testing.T, hurl string) []Violation {
	t.Helper()
	return lintDir(t, writeSuite(t, map[string]string{metaFile: validMeta, "a.hurl": hurl}))
}

func rules(violations []Violation) []string {
	var out []string
	for _, v := range violations {
		out = append(out, v.Rule)
	}
	return out
}

func wantRules(t *testing.T, got []Violation, want ...string) {
	t.Helper()
	if !slices.Equal(rules(got), want) {
		t.Fatalf("violations = %v, want rules %v", got, want)
	}
}

func TestLintPassExample(t *testing.T) {
	suites, violations, err := LintRoot("testdata/pass")
	if err != nil || suites != 1 || len(violations) != 0 {
		t.Fatalf("suites = %d, violations = %v, err = %v", suites, violations, err)
	}
}

// testdata/violations/<규칙>은 그 규칙 하나만 어긴다.
func TestLintViolationExamples(t *testing.T) {
	all := []string{
		"meta_missing", "meta_invalid", "name", "unexpected_file", "syntax", "no_request", "no_assert",
		"status_wildcard", "no_failure_path", "target", "option",
	}
	for _, rule := range all {
		t.Run(rule, func(t *testing.T) {
			suites, violations, err := LintRoot(filepath.Join("testdata", "violations", rule))
			if err != nil || suites != 1 {
				t.Fatalf("suites = %d, err = %v", suites, err)
			}
			wantRules(t, violations, rule)
			if !strings.HasPrefix(violations[0].File, "svc") {
				t.Fatalf("file = %q", violations[0].File)
			}
		})
	}
}

func TestLintRequiresFailurePath(t *testing.T) {
	for _, status := range []string{"200", "302", "500"} {
		got := lintHurl(t, "GET {{base_url}}/a\nHTTP "+status+"\n")
		wantRules(t, got, "no_failure_path")
		if got[0].File != "svc" || got[0].Line != 0 {
			t.Fatalf("violation = %+v", got[0])
		}
	}
	// 4xx는 서비스의 어느 파일에 있어도 된다.
	dir := writeSuite(t, map[string]string{metaFile: validMeta, "a.hurl": "GET {{base_url}}/a\nHTTP 200\n", "b.hurl": validHurl})
	wantRules(t, lintDir(t, dir))
}

func TestLintRejectsRequestWithoutResponse(t *testing.T) {
	got := lintHurl(t, "GET {{base_url}}/a\n\n"+validHurl)
	wantRules(t, got, "no_assert")
	if got[0].File != "svc/a.hurl" || got[0].Line != 1 {
		t.Fatalf("violation = %+v", got[0])
	}
}

func TestLintRejectsWildcardStatus(t *testing.T) {
	got := lintHurl(t, validHurl+"GET {{base_url}}/a\nHTTP *\n")
	wantRules(t, got, "status_wildcard")
}

func TestLintNoRequest(t *testing.T) {
	wantRules(t, lintDir(t, writeSuite(t, map[string]string{metaFile: validMeta})), "no_request", "no_failure_path")
}

func TestLintOptions(t *testing.T) {
	lint := func(t *testing.T, option string) []Violation {
		return lintHurl(t, "GET {{base_url}}/a\n[Options]\n"+option+"\nHTTP 404\n")
	}
	for name, option := range map[string]string{
		"skip": "skip: true", "repeat": "repeat: 0", "retry": "retry: 3", "variable": "variable: base_url=http://x",
		"proxy": "proxy: x:1", "resolve": "resolve: a:1:127.0.0.1", "connect-to": "connect-to: a:1:b:2",
		"insecure": "insecure: true",
	} {
		t.Run(name, func(t *testing.T) {
			got := lint(t, option)
			wantRules(t, got, "option")
			if got[0].Line != 3 {
				t.Fatalf("violation = %+v", got[0])
			}
		})
	}
	for _, option := range []string{"compressed: true", "delay: 1", "location: true", "max-redirs: 1"} {
		wantRules(t, lint(t, option))
	}
}

func TestLintRejectsOtherHost(t *testing.T) {
	for _, url := range []string{"http://other.invalid/a", "{{base_url}}", "{{base_url}}.invalid/a", "{{other}}/a"} {
		wantRules(t, lintHurl(t, "GET "+url+"\nHTTP 404\n"), "target")
	}
}

func TestViolationString(t *testing.T) {
	v := Violation{File: "svc/a.hurl", Line: 3, Rule: "option", Detail: "x"}
	if got := v.String(); got != "svc/a.hurl:3: option: x" {
		t.Fatal(got)
	}
	v = Violation{File: "::error::a\n##[x].hurl", Rule: "name", Detail: "##[error]y"}
	if got := v.String(); !strings.HasPrefix(got, `"::error::a\n## [x].hurl":0:`) || strings.Contains(got, "##[") {
		t.Fatal(got)
	}
}
