package guard

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestSummaryEscapes(t *testing.T) {
	nasty := "<img src=x>|![i](http://example.invalid)\n`*_~\\"
	got := Summary(
		[]FileChange{{Path: nasty, After: []byte("x")}},
		[]Weakening{{Path: "p", Line: 3, Kind: kindAssertRemoved, Before: nasty, After: strings.Repeat("가", maxCell+1)}},
		"", notApproved("%s", nasty))
	escaped := "<code>&lt;img src=x&gt;&#124;!&#91;i&#93;(http://example.invalid) &#96;&#42;&#95;&#126;&#92;</code>"
	for _, want := range []string{
		"| " + escaped + " | 추가 |\n",
		"| <code>p</code> | 3 | assert_removed | " + escaped + " | <code>" + strings.Repeat("가", maxCell) + "…</code> |\n",
		"- 결과: 승인 없음\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("summary에 %q가 없음:\n%s", want, got)
		}
	}
	if strings.Contains(got, "<img") || strings.Contains(got, "![") {
		t.Errorf("이스케이프하지 않은 문구:\n%s", got)
	}
}

func TestSummaryResult(t *testing.T) {
	changes := []FileChange{{Path: "a", Before: []byte("x")}, {Path: "b", Before: []byte("x"), After: []byte("y")}}
	got := Summary(changes, nil, "owner", nil)
	for _, want := range []string{"결과: 승인됨", "<code>owner</code>", "| <code>a</code> | 삭제 |", "| <code>b</code> | 수정 |", "약해진 단언 0건"} {
		if !strings.Contains(got, want) {
			t.Errorf("summary에 %q가 없음:\n%s", want, got)
		}
	}
	if got := Summary(changes, nil, "", errors.New("boom")); !strings.Contains(got, "결과: 판정 불가") {
		t.Errorf("summary = %s", got)
	}
}

func TestSummaryRowLimit(t *testing.T) {
	long := strings.Repeat("|", maxCell)
	changes := make([]FileChange, 2000)
	w := make([]Weakening, 2000)
	for i := range changes {
		changes[i] = FileChange{Path: long, After: []byte("x")}
		w[i] = Weakening{Path: long, Line: i + 1, Kind: kindAssertRemoved, Before: long, After: long}
	}
	got := Summary(changes, w, "owner", nil)
	// GitHub Actions의 step 요약 상한은 1MiB다.
	if len(got) > 1<<20 {
		t.Fatalf("요약이 %d바이트", len(got))
	}
	for _, want := range []string{"### 바뀐 파일", "### 약해진 단언 2000건"} {
		if !strings.Contains(got, want) {
			t.Errorf("summary에 %q가 없음", want)
		}
	}
	for _, c := range []struct{ row, omitted string }{
		{"| 추가 |\n", "표시하지 않은 파일 %d건"},
		{"| assert_removed |", "표시하지 않은 단언 %d건"},
	} {
		shown := strings.Count(got, c.row)
		want := fmt.Sprintf(c.omitted, 2000-shown)
		if shown == 0 || !strings.Contains(got, want) {
			t.Errorf("보인 행 %d개, %q가 없음", shown, want)
		}
	}
}
