package notes

import (
	"regexp"
	"slices"
	"strings"

	"github.com/bot-loop/deploy-check/merged"
)

// titlePrefix는 Conventional Commits 1.0.0의 "<type>[(scope)][!]: "다.
var titlePrefix = regexp.MustCompile(`^([A-Za-z0-9_-]+)(?:\([^()]*\))?(!)?: `)

// classify는 pr이 들어갈 절 id를 돌려준다. 위에서부터 먼저 맞는 규칙을 쓴다.
func classify(r Rules, pr merged.PR) string {
	prefix := titlePrefix.FindStringSubmatch(pr.Title)
	if (prefix != nil && prefix[2] == "!") || hasBreakingFooter(pr.Body) {
		return r.Breaking
	}
	for _, l := range r.Labels {
		if slices.ContainsFunc(pr.Labels, func(name string) bool { return strings.EqualFold(name, l.Label) }) {
			return l.Section
		}
	}
	if prefix != nil {
		if section, ok := r.Types[strings.ToLower(prefix[1])]; ok {
			return section
		}
	}
	return r.Fallback
}

// hasBreakingFooter의 표기는 대문자만 인정한다.
func hasBreakingFooter(body string) bool {
	for line := range strings.SplitSeq(body, "\n") {
		if strings.HasPrefix(line, "BREAKING CHANGE: ") || strings.HasPrefix(line, "BREAKING-CHANGE: ") {
			return true
		}
	}
	return false
}
