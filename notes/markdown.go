package notes

import (
	"cmp"
	"fmt"
	"strings"
	"unicode"

	"github.com/bot-loop/deploy-check/run"
)

const (
	// maxMarkdown은 promote_deploy의 notes 상한과 같은 바이트 수다.
	maxMarkdown = 65536
	maxTitle    = 200
	zeroWidth   = "\u200b"
)

var verdictLabels = map[run.Verdict]string{run.Pass: "통과", run.Fail: "실패", run.Undecidable: "판정 불가"}

// urlEscaper는 링크 목적지를 끝내거나 바꾸는 문자를 인코딩한다.
var urlEscaper = strings.NewReplacer("(", "%28", ")", "%29", "<", "%3C", ">", "%3E")

// Markdown은 notes.md의 내용이다. 65,536바이트를 넘으면 뒤 절의 항목부터 줄이고 줄인 수를 적는다.
func (n Notes) Markdown() string {
	hidden := make([]int, len(n.Sections))
	out := n.render(hidden)
	for i := len(n.Sections) - 1; i >= 0; i-- {
		for len(out) > maxMarkdown && hidden[i] < len(n.Sections[i].PullRequests) {
			hidden[i]++
			out = n.render(hidden)
		}
	}
	return out
}

// render는 절마다 뒤에서 hidden개를 빼고 쓴다.
func (n Notes) render(hidden []int) string {
	total := 0
	for _, s := range n.Sections {
		total += len(s.PullRequests)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "# %s %s 배포 노트\n\n", escape(n.Service), escape(n.TargetVersion))
	// From과 To는 merged.CheckRef를 거쳐 백틱과 줄바꿈이 없다.
	fmt.Fprintf(&b, "- 범위: `%s`...`%s`\n", n.From, n.To)
	fmt.Fprintf(&b, "- 배포 확인: %s ([결과](%s))\n", verdictLabels[n.Check.Verdict], urlEscaper.Replace(n.Check.URL))
	fmt.Fprintf(&b, "- PR %d건, PR 없이 들어온 커밋 %d건\n", total, n.DirectCommits)
	if total == 0 {
		b.WriteString("\n변경된 PR 없음\n")
	}
	server := strings.TrimSuffix(cmp.Or(n.ServerURL, DefaultServerURL), "/")
	for i, s := range n.Sections {
		fmt.Fprintf(&b, "\n## %s\n\n", s.Title)
		for _, p := range s.PullRequests[:len(s.PullRequests)-hidden[i]] {
			link := fmt.Sprintf("%s/%s/pull/%d", server, n.Repository, p.Number)
			fmt.Fprintf(&b, "- %s ([#%d](%s))\n", escape(p.Title), p.Number, urlEscaper.Replace(link))
		}
		if hidden[i] > 0 {
			fmt.Fprintf(&b, "- 표시하지 않은 PR %d건\n", hidden[i])
		}
	}
	return b.String()
}

// escape는 바깥에서 온 글을 Markdown 한 줄의 글자로만 읽히게 한다.
func escape(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || r == '\u2028' || r == '\u2029' {
			return ' '
		}
		return r
	}, s)
	var b strings.Builder
	for _, r := range truncate(s, maxTitle) {
		// ASCII 문장 부호는 백슬래시를 붙이면 글자 그대로다.
		if r < unicode.MaxASCII && (unicode.IsPunct(r) || unicode.IsSymbol(r)) {
			b.WriteByte('\\')
		}
		b.WriteRune(r)
		if r == '@' {
			b.WriteString(zeroWidth)
		}
	}
	return b.String()
}
