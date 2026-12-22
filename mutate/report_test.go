package mutate

import (
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/bot-loop/deploy-check/demo"
	"github.com/bot-loop/deploy-check/run"
)

func row(name string, o Outcome, evidence string) Row {
	return Row{Mutation: demo.Mutation{Name: name}, Outcome: o, Evidence: evidence}
}

func wantContains(t *testing.T, doc string, wants ...string) {
	t.Helper()
	for _, want := range wants {
		if !strings.Contains(doc, want) {
			t.Errorf("missing %q in\n%s", want, doc)
		}
	}
}

func TestMarkdownListsMissed(t *testing.T) {
	doc := Report{
		Rows: []Row{
			row("status-items", Detected, "items.hurl:2"),
			row("field-items", Missed, ""),
			row("delay-items", Detected, "items.hurl:6"),
		},
		SuiteDigest: "sha256:abc",
		HurlVersion: run.HurlVersion,
		StartedAt:   time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC),
	}.Markdown("초안 기대값")

	wantContains(t, doc,
		"- 거짓 통과율: 33.3% (놓친 수 1 / 판정이 난 수 3)",
		"- 판정 불가: 0",
		"- Hurl: 8.1.0",
		"- Go: "+runtime.Version(),
		"- OS와 아키텍처: "+runtime.GOOS+"/"+runtime.GOARCH,
		"- 실행 시각: 2026-01-02T03:04:05Z",
		"- 기대값 다이제스트: `sha256:abc`",
		"\n초안 기대값\n",
		"| `status-items` | detected | items.hurl:2 |",
		"| `field-items` | missed |  |",
		"값이 틀린 응답이나 간헐적 실패는 포함하지 않음",
		"다른 서비스에 적용할 수 없음",
	)
	if strings.Contains(doc, "측정 미완료") {
		t.Error("complete measurement marked incomplete")
	}
}

func TestMarkdownUndecidableIsIncomplete(t *testing.T) {
	doc := Report{Rows: []Row{
		row("status-items", Missed, ""),
		row("field-items", Detected, "items.hurl:5"),
		row("delay-items", Undecidable, "timeout"),
	}}.Markdown("note")

	wantContains(t, doc,
		"- 거짓 통과율: 50.0% (놓친 수 1 / 판정이 난 수 2)",
		"- 판정 불가: 1",
		"| `delay-items` | undecidable | timeout |",
	)
	if head, _, _ := strings.Cut(doc, "거짓 통과율:"); !strings.Contains(head, "측정 미완료") {
		t.Errorf("incomplete mark is not at the top\n%s", doc)
	}
}

func TestMarkdownNoDecidedRows(t *testing.T) {
	doc := Report{Rows: []Row{row("status-items", Undecidable, "timeout")}}.Markdown("note")
	wantContains(t, doc, "- 거짓 통과율: 계산 불가 (놓친 수 0 / 판정이 난 수 0)")
	if strings.Contains(doc, "NaN") {
		t.Errorf("doc = %s", doc)
	}
}
