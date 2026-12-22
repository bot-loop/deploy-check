package run

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/bot-loop/deploy-check/suite"
)

// files는 파일마다 요청이 requests개 적힌 기대값 목록이다.
func files(requests int, names ...string) []suite.File {
	out := make([]suite.File, len(names))
	for i, name := range names {
		out[i] = suite.File{Name: name, Entries: make([]suite.Entry, requests)}
	}
	return out
}

var smoke = files(2, "smoke.hurl")

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "report", name+".json"))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func wantJudged(t *testing.T, got Result, verdict Verdict, reason Reason) {
	t.Helper()
	if got.Verdict != verdict || got.Reason != reason {
		t.Fatalf("got %s %q, want %s %q (%+v)", got.Verdict, got.Reason, verdict, reason, got.Files)
	}
}

func TestJudgePass(t *testing.T) {
	got := judge(0, smoke, fixture(t, "pass"))
	wantJudged(t, got, Pass, "")
	f := got.Files[0]
	if f.Name != "smoke.hurl" || f.Verdict != Pass || f.Requests != 2 || f.Asserts != 4 || len(f.Failures) != 0 {
		t.Fatalf("file = %+v", f)
	}
}

func TestJudgeAssertFailed(t *testing.T) {
	got := judge(4, smoke, fixture(t, "assert_failed"))
	wantJudged(t, got, Fail, "")
	failures := got.Files[0].Failures
	if len(failures) != 1 || failures[0].Request != 3 || failures[0].Line != 9 ||
		!strings.Contains(failures[0].Message, "actual value is <404>") {
		t.Fatalf("failures = %+v", failures)
	}
}

func TestJudgeExitCodes(t *testing.T) {
	for _, code := range []int{-1, 1, 2, 5, 127} {
		wantJudged(t, judge(code, smoke, fixture(t, "pass")), Undecidable, ToolExit)
		wantJudged(t, judge(code, smoke, nil), Undecidable, ToolExit)
	}
	for _, code := range []int{3, 4} {
		wantJudged(t, judge(code, smoke, fixture(t, "assert_failed")), Fail, "")
	}
}

func TestJudgeReportMissingOrInvalid(t *testing.T) {
	wantJudged(t, judge(0, smoke, nil), Undecidable, ReportMissing)
	for _, data := range []string{"", "not json", `{}`, `[] []`} {
		wantJudged(t, judge(0, smoke, []byte(data)), Undecidable, ReportInvalid)
	}
	huge := append(fixture(t, "pass"), bytes.Repeat([]byte(" "), maxReport)...)
	wantJudged(t, judge(0, smoke, huge), Undecidable, ReportInvalid)
}

func TestJudgeMissingField(t *testing.T) {
	wantJudged(t, judge(0, smoke, fixture(t, "missing_field")), Undecidable, ReportInvalid)
	full := `[{"filename":"./smoke.hurl","success":true,"entries":[{"index":1,"asserts":[{"success":true,"line":2}]}]}]`
	wantJudged(t, judge(0, files(1, "smoke.hurl"), []byte(full)), Pass, "")
	// 각 항목은 full에서 바꿀 부분과 필드 하나를 뺀 결과다.
	for name, edit := range map[string][2]string{
		"filename":       {`"filename":"./smoke.hurl",`, ""},
		"success":        {`"success":true,"entries"`, `"entries"`},
		"entries":        {`,"entries":[{"index":1,"asserts":[{"success":true,"line":2}]}]`, ""},
		"index":          {`"index":1,`, ""},
		"asserts":        {`,"asserts":[{"success":true,"line":2}]`, ""},
		"assert success": {`"success":true,"line"`, `"line"`},
		"assert line":    {`,"line":2`, ""},
	} {
		t.Run(name, func(t *testing.T) {
			data := strings.Replace(full, edit[0], edit[1], 1)
			if data == full {
				t.Fatal("field not removed")
			}
			wantJudged(t, judge(0, smoke, []byte(data)), Undecidable, ReportInvalid)
		})
	}
}

func TestJudgeFileSet(t *testing.T) {
	pass := fixture(t, "pass")
	wantJudged(t, judge(0, files(2, "other.hurl", "smoke.hurl"), pass), Undecidable, ReportMismatch)
	wantJudged(t, judge(0, smoke, fixture(t, "extra_file")), Undecidable, ReportMismatch)
	wantJudged(t, judge(0, smoke, []byte(`[]`)), Undecidable, ReportMismatch)
	wantJudged(t, judge(0, files(2, "other.hurl"), pass), Undecidable, ReportMismatch)

	one := bytes.TrimSpace(pass)
	one = one[1 : len(one)-1]
	twice := slices.Concat([]byte("["), one, []byte(","), one, []byte("]"))
	wantJudged(t, judge(0, smoke, twice), Undecidable, ReportMismatch)
}

func TestJudgeExitCodeContradiction(t *testing.T) {
	wantJudged(t, judge(0, smoke, fixture(t, "assert_failed")), Undecidable, ReportMismatch)
	for _, code := range []int{3, 4} {
		wantJudged(t, judge(code, smoke, fixture(t, "pass")), Undecidable, ReportMismatch)
	}
}

func TestJudgeSuccessWithFailedAssert(t *testing.T) {
	got := judge(0, smoke, fixture(t, "success_with_failed_assert"))
	wantJudged(t, got, Undecidable, ReportMismatch)
}

func TestJudgeNoAssert(t *testing.T) {
	wantJudged(t, judge(0, smoke, fixture(t, "no_assert")), Undecidable, NoAssert)
	empty := `[{"filename":"./smoke.hurl","success":true,"entries":[]}]`
	wantJudged(t, judge(0, smoke, []byte(empty)), Undecidable, NoAssert)
}

func TestJudgeRuntimeError(t *testing.T) {
	got := judge(3, smoke, fixture(t, "runtime_error"))
	wantJudged(t, got, Undecidable, RuntimeError)
	if got.Files[0].Verdict != Undecidable {
		t.Fatalf("file = %+v", got.Files[0])
	}
}

func TestJudgeRetriedEntryUsesLast(t *testing.T) {
	got := judge(0, smoke, fixture(t, "retried"))
	wantJudged(t, got, Pass, "")
	if f := got.Files[0]; f.Requests != 2 || f.Asserts != 4 {
		t.Fatalf("file = %+v", f)
	}
}

func TestJudgeFailBeatsUndecidable(t *testing.T) {
	file := func(name, asserts string, success bool) string {
		s := "false"
		if success {
			s = "true"
		}
		return `{"filename":"./` + name + `","success":` + s + `,"entries":[{"index":1,"asserts":[` + asserts + `]}]}`
	}
	noAssert := file("a.hurl", "", true)
	runtimeErr := file("b.hurl", "", false)
	failed := file("c.hurl", `{"success":false,"line":2}`, false)
	names := files(1, "a.hurl", "b.hurl", "c.hurl")

	got := judge(3, names, []byte("["+failed+","+runtimeErr+","+noAssert+"]"))
	wantJudged(t, got, Fail, "")
	if got.Files[0].Name != "a.hurl" || got.Files[2].Name != "c.hurl" {
		t.Fatalf("files not in name order: %+v", got.Files)
	}
	// 판정 불가만 있으면 이름순 첫 파일의 이유를 쓴다.
	got = judge(3, names[:2], []byte("["+runtimeErr+","+noAssert+"]"))
	wantJudged(t, got, Undecidable, NoAssert)
}

func TestJudgeEntriesMissing(t *testing.T) {
	for _, declared := range []int{1, 3} {
		got := judge(0, files(declared, "smoke.hurl"), fixture(t, "pass"))
		wantJudged(t, got, Undecidable, EntriesMissing)
		if f := got.Files[0]; f.Requests != 2 || f.DeclaredRequests != declared {
			t.Fatalf("file = %+v", f)
		}
	}
	// 같은 index가 떨어져 두 번 나와도 서로 다른 요청 수로 센다.
	repeated := `[{"filename":"./smoke.hurl","success":true,"entries":[` +
		`{"index":1,"asserts":[{"success":true,"line":2}]},{"index":2,"asserts":[{"success":true,"line":5}]},` +
		`{"index":1,"asserts":[{"success":true,"line":2}]}]}]`
	wantJudged(t, judge(0, files(3, "smoke.hurl"), []byte(repeated)), Undecidable, EntriesMissing)
	// 실패한 파일은 첫 실패에서 멈추므로 요청 수를 대조하지 않는다.
	wantJudged(t, judge(4, files(9, "smoke.hurl"), fixture(t, "assert_failed")), Fail, "")
}
