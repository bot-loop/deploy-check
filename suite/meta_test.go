package suite

import (
	"strings"
	"testing"
)

func TestLintMeta(t *testing.T) {
	t.Run("missing", func(t *testing.T) {
		got := lintDir(t, writeSuite(t, map[string]string{"a.hurl": validHurl}))
		wantRules(t, got, "meta_missing")
	})
	replace := func(old, new string) string { return strings.Replace(validMeta, old, new, 1) }
	for name, meta := range map[string]string{
		"unknown_field":    validMeta + "note: x\n",
		"rule_source":      replace("human", "rule"),
		"duplicate_key":    validMeta + "owner: other-team\n",
		"two_documents":    validMeta + "---\n" + validMeta,
		"empty":            "",
		"not_yaml":         "service: [",
		"service_mismatch": replace("svc", "other"),
		"no_service":       replace("service: svc\n", ""),
		"no_owner":         replace("owner: platform-team\n", ""),
		"short_owner":      replace("platform-team", "ab"),
		"long_owner":       replace("platform-team", strings.Repeat("a", 41)),
		"upper_owner":      replace("platform-team", "Platform"),
		"no_source":        replace("expected_source: human\n", ""),
	} {
		t.Run(name, func(t *testing.T) {
			got := lintDir(t, writeSuite(t, map[string]string{metaFile: meta, "a.hurl": validHurl}))
			wantRules(t, got, "meta_invalid")
			if strings.Contains(got[0].String(), "\n") {
				t.Fatalf("violation is not one line: %q", got[0].String())
			}
		})
	}
}
