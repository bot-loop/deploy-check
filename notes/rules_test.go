package notes

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func defaults(t *testing.T) Rules {
	t.Helper()
	r, err := LoadRules("")
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func writeRules(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "rules.yaml")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestLoadRulesDefault(t *testing.T) {
	r := defaults(t)
	var ids []string
	for _, s := range r.Sections {
		ids = append(ids, s.ID)
	}
	if got, want := strings.Join(ids, ","), "breaking,feature,fix,performance,docs,internal,other"; got != want {
		t.Errorf("sections = %s, want %s", got, want)
	}
	fromFile, err := LoadRules("rules.yaml")
	if err != nil || fromFile.Digest != r.Digest || !strings.HasPrefix(r.Digest, "sha256:") {
		t.Errorf("digest = %q, %q, err = %v", r.Digest, fromFile.Digest, err)
	}
}

func TestLoadRules(t *testing.T) {
	const valid = `schema_version: 1
sections: [{id: a, title: A}, {id: b, title: B}]
breaking: a
fallback: b
labels: [{label: bug, section: a}]
types: {feat: a}
`
	if _, err := LoadRules(writeRules(t, valid)); err != nil {
		t.Fatal(err)
	}
	// 각 사례는 valid의 한 곳만 바꾼다. want는 오류 문구에 있어야 하는 것이다.
	for name, tc := range map[string]struct{ old, new, want string }{
		"unknown_section":   {"section: a", "section: c", `"c"`},
		"unknown_breaking":  {"breaking: a", "breaking: c", `"c"`},
		"unknown_fallback":  {"fallback: b", "fallback: c", `"c"`},
		"unknown_type":      {"feat: a", "feat: c", `"c"`},
		"unknown_field":     {"breaking: a", "breaking: a\nskip: [chore]", "skip"},
		"duplicate_section": {"id: b", "id: a", "겹침"},
		"duplicate_label":   {"section: a}]", "section: a}, {label: Bug, section: b}]", "겹침"},
		"duplicate_type":    {"feat: a", "feat: a, Feat: b", "겹침"},
		"empty_title":       {"title: B", `title: ""`, "title"},
		"schema_version":    {"schema_version: 1", "schema_version: 2", "schema_version"},
		"second_document":   {"types: {feat: a}", "types: {feat: a}\n---\nschema_version: 1", "하나"},
	} {
		t.Run(name, func(t *testing.T) {
			if !strings.Contains(valid, tc.old) {
				t.Fatalf("%q가 없음", tc.old)
			}
			_, err := LoadRules(writeRules(t, strings.Replace(valid, tc.old, tc.new, 1)))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("err = %v, want %q", err, tc.want)
			}
		})
	}
	if _, err := LoadRules(filepath.Join(t.TempDir(), "none.yaml")); err == nil {
		t.Error("없는 파일을 읽음")
	}
}
