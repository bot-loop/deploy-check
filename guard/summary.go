package guard

import (
	"errors"
	"fmt"
	"html"
	"strings"
)

// 표 한 칸의 상한. 긴 본문으로 CI 요약 상한을 넘겨 목록이 사라지지 않게 한다.
const maxCell = 300

// maxSummary는 Actions의 step 요약 상한 1MiB에 여유를 둔 값이다. 바뀐 파일 표는 절반까지만 쓴다.
const maxSummary = 900 << 10

// HTML 태그 사이의 글도 Markdown으로 읽혀 링크와 이미지가 될 수 있어 문자 참조로 바꾼다.
var cellEscaper = strings.NewReplacer(
	"\r", " ", "\n", " ", "|", "&#124;", "[", "&#91;", "]", "&#93;",
	"*", "&#42;", "_", "&#95;", "`", "&#96;", "~", "&#126;", `\`, "&#92;",
)

// cell은 PR에서 온 문구를 표 칸에 넣을 모양으로 바꾼다.
func cell(text string) string {
	if text == "" {
		return ""
	}
	if r := []rune(text); len(r) > maxCell {
		text = string(r[:maxCell]) + "…"
	}
	return "<code>" + cellEscaper.Replace(html.EscapeString(text)) + "</code>"
}

// Summary는 승인 여부, 바뀐 파일, 약해진 단언을 Markdown으로 쓴다.
func Summary(changes []FileChange, w []Weakening, approver string, err error) string {
	var b strings.Builder
	b.WriteString("## 기대값 승인\n\n")
	switch {
	case errors.Is(err, ErrNotApproved):
		fmt.Fprintf(&b, "- 결과: 승인 없음\n- 이유: %s\n", cell(err.Error()))
	case err != nil:
		fmt.Fprintf(&b, "- 결과: 판정 불가\n- 이유: %s\n", cell(err.Error()))
	default:
		fmt.Fprintf(&b, "- 결과: 승인됨\n- 승인한 사람: %s\n", cell(approver))
	}
	b.WriteString("\n### 바뀐 파일\n\n| 파일 | 변경 |\n|---|---|\n")
	for i, c := range changes {
		kind := "수정"
		switch {
		case c.Before == nil:
			kind = "추가"
		case c.After == nil:
			kind = "삭제"
		}
		row := fmt.Sprintf("| %s | %s |\n", cell(c.Path), kind)
		if b.Len()+len(row) > maxSummary/2 {
			fmt.Fprintf(&b, "\n표시하지 않은 파일 %d건. job 로그의 `changed:` 줄에서 확인\n", len(changes)-i)
			break
		}
		b.WriteString(row)
	}
	fmt.Fprintf(&b, "\n### 약해진 단언 %d건\n", len(w))
	if len(w) == 0 {
		return b.String()
	}
	b.WriteString("\n| 파일 | 줄 | 종류 | 이전 | 이후 |\n|---|---|---|---|---|\n")
	for i, item := range w {
		row := fmt.Sprintf("| %s | %d | %s | %s | %s |\n",
			cell(item.Path), item.Line, item.Kind, cell(item.Before), cell(item.After))
		if b.Len()+len(row) > maxSummary {
			fmt.Fprintf(&b, "\n표시하지 않은 단언 %d건. job 로그의 `weakened:` 줄에서 확인\n", len(w)-i)
			break
		}
		b.WriteString(row)
	}
	return b.String()
}
