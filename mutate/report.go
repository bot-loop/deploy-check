package mutate

import (
	"fmt"
	"runtime"
	"strings"
	"time"
)

// FalsePass는 놓친 수와 판정이 난 수(잡은 수 + 놓친 수)다. 판정 불가는 세지 않는다.
func (r Report) FalsePass() (missed, decided int) {
	for _, row := range r.Rows {
		switch row.Outcome {
		case Missed:
			missed++
			decided++
		case Detected:
			decided++
		}
	}
	return missed, decided
}

// Markdown은 측정 문서다. note에는 기대값이 어떤 상태인지를 적는다.
func (r Report) Markdown(note string) string {
	missed, decided := r.FalsePass()
	undecidable := len(r.Rows) - decided

	var b strings.Builder
	line := func(format string, args ...any) { _, _ = fmt.Fprintf(&b, format+"\n", args...) }

	line("# 데모 서비스 돌연변이 거짓 통과율\n")
	if undecidable > 0 {
		line("**측정 미완료**: 판정 불가 %d개\n", undecidable)
	}
	rate := "계산 불가"
	if decided > 0 {
		rate = fmt.Sprintf("%.1f%%", float64(missed)/float64(decided)*100)
	}
	line("- 거짓 통과율: %s (놓친 수 %d / 판정이 난 수 %d)", rate, missed, decided)
	line("- 판정 불가: %d", undecidable)

	line("\n## 환경\n")
	line("- Hurl: %s", r.HurlVersion)
	line("- Go: %s", runtime.Version())
	line("- OS와 아키텍처: %s/%s", runtime.GOOS, runtime.GOARCH)
	line("- 실행 시각: %s", r.StartedAt.UTC().Format(time.RFC3339))
	line("- 기대값 다이제스트: `%s`", r.SuiteDigest)

	line("\n## 기대값 상태\n")
	line("%s", note)

	line("\n## 돌연변이별 결과\n")
	line("| 돌연변이 | 결과 | 근거 |")
	line("|---|---|---|")
	for _, row := range r.Rows {
		line("| `%s` | %s | %s |", row.Mutation.Name, row.Outcome, row.Evidence)
	}

	line("\n## 해석의 한계\n")
	line("- 돌연변이는 응답 7개와 종류 3개의 조합이고 값이 틀린 응답이나 간헐적 실패는 포함하지 않음")
	line("- 데모 서비스의 비율을 다른 서비스에 적용할 수 없음")
	return b.String()
}
