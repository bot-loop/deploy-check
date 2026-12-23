package notes

import (
	"fmt"
	"strings"
	"testing"

	"github.com/bot-loop/deploy-check/merged"
	"github.com/bot-loop/deploy-check/run"
	"github.com/bot-loop/deploy-check/summary"
)

func markdown(t *testing.T, verdict run.Verdict, rng merged.Range) string {
	t.Helper()
	n := Build(defaults(t), rng, result(verdict), "https://example.com/runs/1")
	n.Repository = "example/demo"
	return n.Markdown()
}

func TestMarkdownEscapesTitle(t *testing.T) {
	for name, tc := range map[string]struct{ title, want string }{
		"link":    {"[x](http://e.test)", `- \[x\]\(http\:\/\/e\.test\) ([#1](`},
		"html":    {"<img src=x> &amp;", `- \<img src\=x\> \&amp\; ([#1](`},
		"newline": {"a\r\n## b\tc\u2028d\x00e", `- a  \#\# b c d e ([#1](`},
		"mention": {"@team 확인", "- \\@\u200bteam 확인 ([#1]("},
		"symbols": {"`a` *b* _c_ ~d~ |e| $f ^g +h \\", "- \\`a\\` \\*b\\* \\_c\\_ \\~d\\~ \\|e\\| \\$f \\^g \\+h \\\\ ([#1]("},
		"long":    {strings.Repeat("가", 201), "- " + strings.Repeat("가", 200) + " ([#1]("},
	} {
		t.Run(name, func(t *testing.T) {
			got := markdown(t, run.Pass, merged.Range{PRs: []merged.PR{
				{Number: 1, Title: tc.title, URL: "https://evil.example/x"},
			}})
			want := tc.want + "https://github.com/example/demo/pull/1))\n"
			if !strings.Contains(got, "\n"+want) {
				t.Errorf("Markdown:\n%q\nwant line %q", got, want)
			}
		})
	}
}

func TestMarkdownEscapesHeadingAndLinks(t *testing.T) {
	res := result(run.Pass)
	res.TargetVersion = "v2\n## @x"
	n := Build(defaults(t), merged.Range{PRs: []merged.PR{{Number: 3, Title: "a"}}}, res, "https://example.com/a)(b<c>")
	n.Repository, n.ServerURL = "example/demo", "https://git.example.com/"
	got := n.Markdown()
	for _, want := range []string{
		"# demo v2 \\#\\# \\@\u200bx 배포 노트\n",
		"([결과](https://example.com/a%29%28b%3Cc%3E))\n",
		"([#3](https://git.example.com/example/demo/pull/3))\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("Markdown:\n%q\nwant %q", got, want)
		}
	}
}

// notes.json의 절 제목은 규칙 파일 밖에서 바뀔 수 있다.
func TestMarkdownEscapesSectionTitle(t *testing.T) {
	n := Build(defaults(t), merged.Range{PRs: []merged.PR{{Number: 3, Title: "a"}}}, result(run.Pass), "https://e.test/1")
	n.Sections[0].Title = "x\n\n[y](https://e.test) @team"
	got := n.Markdown()
	want := "\n## x  \\[y\\]\\(https\\:\\/\\/e\\.test\\) \\@\u200bteam\n"
	if !strings.Contains(got, want) {
		t.Errorf("Markdown:\n%q\nwant %q", got, want)
	}
}

func TestMarkdownCheckVerdict(t *testing.T) {
	for verdict, label := range map[run.Verdict]string{run.Pass: "통과", run.Fail: "실패", run.Undecidable: "판정 불가"} {
		t.Run(string(verdict), func(t *testing.T) {
			got := markdown(t, verdict, merged.Range{})
			if want := "- 배포 확인: " + label + " ([결과](https://example.com/runs/1))\n"; !strings.Contains(got, want) {
				t.Errorf("Markdown:\n%s\nwant %q", got, want)
			}
		})
	}
}

func TestMarkdownDirectCommits(t *testing.T) {
	got := markdown(t, run.Pass, merged.Range{From: "v1", To: "v2", DirectCommits: 3})
	want := "# demo v2 배포 노트\n\n- 범위: `v1`...`v2`\n- 배포 확인: 통과 ([결과](https://example.com/runs/1))\n" +
		"- PR 0건, PR 없이 들어온 커밋 3건\n\n변경된 PR 없음\n"
	if got != want {
		t.Errorf("Markdown:\n%q\nwant:\n%q", got, want)
	}
}

func TestMarkdownLimit(t *testing.T) {
	var rng merged.Range
	const features, others = 100, 400
	for i := range features + others {
		title := "feat: " + strings.Repeat("가", 150)
		if i >= features {
			title = strings.Repeat("나", 150)
		}
		rng.PRs = append(rng.PRs, merged.PR{Number: i + 1, Title: title})
	}
	got := markdown(t, run.Pass, rng)
	shown := strings.Count(got, "([#")
	hidden := features + others - shown
	// 뒤 절만 줄고, 한 건을 더 실을 자리는 없다.
	if len(got) > 65536 || len(got) < 65536-600 || strings.Count(got, `- feat\: `) != features || hidden == 0 ||
		!strings.HasSuffix(got, fmt.Sprintf("\n- 표시하지 않은 PR %d건\n", hidden)) ||
		!strings.Contains(got, "- PR 500건,") || !strings.Contains(got, "/pull/101))") {
		t.Errorf("len = %d, shown = %d, tail = %q", len(got), shown, got[len(got)-200:])
	}

	// 뒤 절을 다 비워도 넘으면 앞 절을 줄인다.
	for i := range rng.PRs {
		if i < 400 {
			rng.PRs[i].Title = "feat: " + strings.Repeat("가", 150)
		}
	}
	got = markdown(t, run.Pass, rng)
	if len(got) > 65536 || !strings.Contains(got, "## 분류하지 못한 변경\n\n- 표시하지 않은 PR 100건\n") ||
		strings.Count(got, "표시하지 않은 PR") != 2 {
		t.Errorf("len = %d, tail = %q", len(got), got[len(got)-300:])
	}
}

func TestMarkdownSummary(t *testing.T) {
	n := Build(defaults(t), merged.Range{From: "v1", To: "v2", PRs: []merged.PR{{Number: 9, Title: "a"}}},
		result(run.Pass), "https://example.com/runs/1")
	n.Repository = "example/demo"
	n.Summary = &summary.Summary{Sentences: []string{"*검사*를 #9에서 고침.", strings.Repeat("가", 250) + " #9"}}
	want := "- PR 1건, PR 없이 들어온 커밋 0건\n\n## 요약\n\n" +
		"- \\*검사\\*를 [#9](https://github.com/example/demo/pull/9)에서 고침\\.\n" +
		"- " + strings.Repeat("가", 250) + " [#9](https://github.com/example/demo/pull/9)\n" +
		"\n모델이 쓴 문장이며 PR 번호의 존재만 확인함\n\n## "
	if got := n.Markdown(); !strings.Contains(got, want) {
		t.Errorf("Markdown:\n%q\nwant %q", got, want)
	}
	n.Summary = &summary.Summary{Sentences: []string{}}
	if got := n.Markdown(); strings.Contains(got, "요약") || strings.Contains(got, "모델이 쓴") {
		t.Errorf("빈 요약 절:\n%s", got)
	}
}

func TestMarkdownLimitWithSummary(t *testing.T) {
	n := Build(defaults(t), merged.Range{PRs: []merged.PR{{Number: 1, Title: "a"}}}, result(run.Pass), "https://example.com/1")
	n.Repository = "example/demo"
	n.Summary = &summary.Summary{}
	for range 100 {
		n.Summary.Sentences = append(n.Summary.Sentences, strings.Repeat("가", 297)+" #1")
	}
	got := n.Markdown()
	shown := strings.Count(got, "- 가")
	if len(got) > 65536 || len(got) < 65536-1100 || shown == 0 || shown == 100 ||
		!strings.Contains(got, fmt.Sprintf("- 표시하지 않은 요약 문장 %d건\n", 100-shown)) ||
		!strings.Contains(got, "- 표시하지 않은 PR 1건\n") {
		t.Errorf("len = %d, shown = %d", len(got), shown)
	}
}
