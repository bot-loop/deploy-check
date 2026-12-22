package guard

import (
	"errors"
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
