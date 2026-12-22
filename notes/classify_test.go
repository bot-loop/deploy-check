package notes

import (
	"testing"

	"github.com/bot-loop/deploy-check/merged"
)

func TestClassify(t *testing.T) {
	r := defaults(t)
	for name, tc := range map[string]struct {
		title, body string
		labels      []string
		want        string
	}{
		"bang":                {title: "feat!: 응답 형식 변경", want: "breaking"},
		"bang_with_scope":     {title: "refactor(api)!: 필드 삭제", want: "breaking"},
		"breaking_footer":     {title: "fix: 검사", body: "설명\r\n\r\nBREAKING CHANGE: 필드 삭제", want: "breaking"},
		"breaking_hyphen":     {title: "검사", body: "BREAKING-CHANGE: 필드 삭제", want: "breaking"},
		"breaking_lowercase":  {title: "fix: 검사", body: "breaking change: 아님", want: "fix"},
		"breaking_mid_line":   {title: "fix: 검사", body: "표기는 BREAKING CHANGE: 로 씀", want: "fix"},
		"breaking_over_label": {title: "feat!: 변경", labels: []string{"bug"}, want: "breaking"},
		"label_over_type":     {title: "feat: 추가", labels: []string{"documentation"}, want: "docs"},
		"label_rule_order":    {title: "추가", labels: []string{"bug", "enhancement"}, want: "feature"},
		"label_case":          {title: "추가", labels: []string{"Breaking-Change"}, want: "breaking"},
		"type_scope":          {title: "perf(list): 색인", want: "performance"},
		"type_case":           {title: "Chore: 정리", want: "internal"},
		"unknown_type":        {title: "style: 정리", want: "other"},
		"type_without_space":  {title: "feat:추가", want: "other"},
		"bang_without_prefix": {title: "주의! 확인: 값", want: "other"},
		"fallback":            {title: "이것저것", labels: []string{"question"}, want: "other"},
	} {
		t.Run(name, func(t *testing.T) {
			got := classify(r, merged.PR{Title: tc.title, Body: tc.body, Labels: tc.labels})
			if got != tc.want {
				t.Errorf("classify = %q, want %q", got, tc.want)
			}
		})
	}
}
