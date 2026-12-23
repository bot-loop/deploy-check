package summary

import (
	"slices"
	"strings"
	"testing"
)

var items = []Item{{Number: 1, Title: "a"}, {Number: 9, Title: "b"}}

func TestCheck(t *testing.T) {
	long := strings.Repeat("가", 298) + "#1"
	for name, tc := range map[string]struct{ sentence, reason string }{
		"grounded":              {"수량 검사를 고침 (#9)", ""},
		"two_references":        {"#1, #9에서 검사를 고침.", ""},
		"version_dot":           {"v1.2 응답을 고침 (#1)!", ""},
		"max_length":            {long, ""},
		"empty":                 {" \t ", "empty"},
		"too_long":              {"가" + long, "too_long"},
		"newline":               {"고침 (#1)\n## 제목", "unsafe"},
		"trailing_newline":      {"고침 (#1)\n", "unsafe"},
		"control":               {"고침\x00 (#1)", "unsafe"},
		"bidi_override":         {"고침 \u202e(#1)", "unsafe"},
		"zero_width_space":      {"고\u200b침 (#1)", "unsafe"},
		"line_separator":        {"고침\u2028(#1)", "unsafe"},
		"link":                  {"http://e.test 참고 (#1)", "unsafe"},
		"link_https_upper":      {"HTTPS://e.test 참고 (#1)", "unsafe"},
		"mention":               {"@team 확인 (#1)", "unsafe"},
		"html":                  {"<img> 추가 (#1)", "unsafe"},
		"less_than":             {"1<2 (#1)", "unsafe"},
		"greater_than":          {"2>1 (#1)", "unsafe"},
		"open_bracket":          {"[x 추가 (#1)", "unsafe"},
		"close_bracket":         {"x] 추가 (#1)", "unsafe"},
		"backtick":              {"`x` 추가 (#1)", "unsafe"},
		"two_sentences":         {"합계를 추가함 (#1). 검사도 고침", "multiple_sentences"},
		"two_after_exclaim":     {"추가! 고침 (#1)", "multiple_sentences"},
		"two_after_question":    {"추가? 고침 (#1)", "multiple_sentences"},
		"two_after_wide_space":  {"추가 (#1).\u3000고침", "multiple_sentences"},
		"no_reference":          {"검사를 고침", "no_reference"},
		"bare_hash":             {"# 1번 검사를 고침", "no_reference"},
		"unknown_reference":     {"검사를 고침 (#7)", "unknown_reference"},
		"mixed_references":      {"검사를 고침 (#1, #7)", "unknown_reference"},
		"prefix_number":         {"검사를 고침 (#12)", "unknown_reference"},
		"leading_zero":          {"검사를 고침 (#01)", "unknown_reference"},
		"unsafe_before_nothing": {"@team", "unsafe"},
	} {
		t.Run(name, func(t *testing.T) {
			kept, removed := Check(items, []string{tc.sentence})
			if tc.reason == "" {
				if !slices.Equal(kept, []string{tc.sentence}) || len(removed) != 0 {
					t.Errorf("kept = %q, removed = %v", kept, removed)
				}
				return
			}
			if len(kept) != 0 || !slices.Equal(removed, []Removed{{Index: 1, Reason: tc.reason}}) {
				t.Errorf("kept = %q, removed = %v, want %s", kept, removed, tc.reason)
			}
		})
	}
}

func TestCheckKeepsOrder(t *testing.T) {
	kept, removed := Check(items, []string{" 첫 (#1) ", "근거 없음", "셋 (#9)", ""})
	if !slices.Equal(kept, []string{"첫 (#1)", "셋 (#9)"}) ||
		!slices.Equal(removed, []Removed{{2, "no_reference"}, {4, "empty"}}) {
		t.Errorf("kept = %q, removed = %v", kept, removed)
	}
}
