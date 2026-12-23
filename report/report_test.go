package report_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/bot-loop/deploy-check/report"
	"github.com/bot-loop/deploy-check/run"
)

const (
	exampleDir  = "testdata/example"
	examplePath = "../docs/examples/report.json"
)

var inputs = []string{"result.json", "compare.json", "suspects.json", "notes.json", "notes.md"}

func readFile(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func writeFile(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

// exampleCopy는 실제 실행에서 만든 출력 파일을 복사한 디렉터리다.
func exampleCopy(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for _, name := range inputs {
		writeFile(t, filepath.Join(dir, name), readFile(t, filepath.Join(exampleDir, name)))
	}
	return dir
}

// set은 dir의 JSON 파일 name의 최상위 값을 바꾼다.
func set(t *testing.T, dir, name, key string, value any) {
	t.Helper()
	path := filepath.Join(dir, name)
	var doc map[string]any
	if err := json.Unmarshal(readFile(t, path), &doc); err != nil {
		t.Fatal(err)
	}
	doc[key] = value
	data, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, path, data)
}

func wantError(t *testing.T, dir, want string) {
	t.Helper()
	if _, err := report.Build(dir, false); err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("Build error = %v, want %q", err, want)
	}
}

func TestExampleMatchesReport(t *testing.T) {
	r, err := report.Build(exampleDir, true)
	if err != nil {
		t.Fatal(err)
	}
	got, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if want := readFile(t, examplePath); !bytes.Equal(append(got, '\n'), want) {
		t.Errorf("report:\n%s\nwant %s:\n%s", got, examplePath, want)
	}
}

func TestBuildVerdict(t *testing.T) {
	for name, tc := range map[string]struct {
		expect, compare string // compare가 ""이면 compare.json이 없음
		require         bool
		verdict         run.Verdict
		reason          run.Reason
	}{
		"pass":                            {"pass", "pass", true, run.Pass, ""},
		"no_compare":                      {"pass", "", false, run.Pass, ""},
		"compare_missing":                 {"pass", "", true, run.Undecidable, run.CompareMissing},
		"compare_missing_expect_fail":     {"fail", "", true, run.Fail, ""},
		"compare_missing_expect_unknown":  {"undecidable", "", true, run.Undecidable, run.Timeout},
		"compare_fail":                    {"pass", "fail", false, run.Fail, ""},
		"compare_fail_expect_unknown":     {"undecidable", "fail", false, run.Fail, ""},
		"compare_undecidable":             {"pass", "undecidable", false, run.Undecidable, run.RequestError},
		"compare_undecidable_expect_fail": {"fail", "undecidable", false, run.Fail, ""},
		"expect_undecidable":              {"undecidable", "pass", false, run.Undecidable, run.Timeout},
		"both_undecidable":                {"undecidable", "undecidable", false, run.Undecidable, run.Timeout},
	} {
		t.Run(name, func(t *testing.T) {
			dir := exampleCopy(t)
			set(t, dir, "result.json", "verdict", tc.expect)
			// 알림 대상은 실패한 확인에만 있다.
			if tc.expect != "fail" {
				if err := os.Remove(filepath.Join(dir, "suspects.json")); err != nil {
					t.Fatal(err)
				}
			}
			if tc.expect == "undecidable" {
				set(t, dir, "result.json", "reason", run.Timeout)
			}
			switch tc.compare {
			case "":
				if err := os.Remove(filepath.Join(dir, "compare.json")); err != nil {
					t.Fatal(err)
				}
			case "undecidable":
				set(t, dir, "compare.json", "reason", run.RequestError)
				fallthrough
			default:
				set(t, dir, "compare.json", "verdict", tc.compare)
			}
			r, err := report.Build(dir, tc.require)
			if err != nil {
				t.Fatal(err)
			}
			if r.Verdict != tc.verdict || r.Reason != tc.reason {
				t.Errorf("verdict = %q %q, want %q %q", r.Verdict, r.Reason, tc.verdict, tc.reason)
			}
		})
	}
}

func TestBuildResultOnly(t *testing.T) {
	dir := exampleCopy(t)
	for _, name := range inputs[1:] {
		if err := os.Remove(filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	r, err := report.Build(dir, false)
	if err != nil {
		t.Fatal(err)
	}
	if r.Compare != nil || r.Suspects != nil || r.Notes != nil || r.Verdict != run.Fail {
		t.Errorf("report = %+v", r)
	}
}

func TestBuildRequiresResult(t *testing.T) {
	dir := exampleCopy(t)
	if err := os.Remove(filepath.Join(dir, "result.json")); err != nil {
		t.Fatal(err)
	}
	if _, err := report.Build(dir, false); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("Build error = %v", err)
	}
}

func TestBuildRejectsOtherVersion(t *testing.T) {
	for _, name := range []string{"compare", "suspects", "notes"} {
		t.Run(name, func(t *testing.T) {
			for key, value := range map[string]string{"service": "other", "target_version": "v1"} {
				dir := exampleCopy(t)
				set(t, dir, name+".json", key, value)
				wantError(t, dir, name+".json: ")
			}
		})
	}
}

// 확인이 실패가 아닌데 있는 suspects.json은 앞 실행의 것이라 보고에 싣지 않는다.
func TestBuildRejectsSuspectsWithoutFail(t *testing.T) {
	for _, verdict := range []run.Verdict{run.Pass, run.Undecidable} {
		dir := exampleCopy(t)
		set(t, dir, "result.json", "verdict", verdict)
		wantError(t, dir, "suspects.json: ")
	}
}

func TestBuildRejectsUnknownField(t *testing.T) {
	for _, name := range []string{"result.json", "compare.json", "suspects.json", "notes.json"} {
		t.Run(name, func(t *testing.T) {
			dir := exampleCopy(t)
			set(t, dir, name, "added", true)
			wantError(t, dir, `unknown field "added"`)
		})
	}
}

// 설계 문서의 compare.json 호환 규칙을 읽는 쪽 동작과 함께 확인한다.
func TestCompareCompatibilityMatchesDesign(t *testing.T) {
	const rule = "결과 파일은 만든 것과 같은 버전이나 더 새 버전의 `report`로 읽음. 더 새 버전은 이전 파일의 없는 필드를 빈 값으로 둠. " +
		"이전 버전은 모르는 필드(예: `requests[].cause`)가 든 파일을 종료 코드 2로 거부하고, 생략돼 든 것이 없으면 읽음"
	if !strings.Contains(string(readFile(t, "../docs/design/v0.2.md")), rule) {
		t.Errorf("docs/design/v0.2.md에 compare.json 호환 규칙이 없음")
	}

	dir := exampleCopy(t)
	// 예시에는 cause가 없다. 필드가 생기기 전의 파일과 같은 모양이다.
	if _, err := report.Build(dir, true); err != nil {
		t.Fatalf("cause 없는 compare.json: %v", err)
	}
	// 읽는 쪽이 모르는 요청 필드는 이전 버전이 cause를 만난 경우와 같다.
	path := filepath.Join(dir, "compare.json")
	var doc map[string]any
	if err := json.Unmarshal(readFile(t, path), &doc); err != nil {
		t.Fatal(err)
	}
	doc["requests"].([]any)[0].(map[string]any)["added"] = true
	data, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, path, data)
	wantError(t, dir, `unknown field "added"`)
}

func TestBuildRejectsInput(t *testing.T) {
	for _, name := range []string{"result.json", "compare.json", "suspects.json", "notes.json"} {
		t.Run("schema_version/"+name, func(t *testing.T) {
			dir := exampleCopy(t)
			set(t, dir, name, "schema_version", 2)
			wantError(t, dir, name+": schema_version 2")
		})
		t.Run("trailing/"+name, func(t *testing.T) {
			dir := exampleCopy(t)
			path := filepath.Join(dir, name)
			writeFile(t, path, append(readFile(t, path), "{}"...))
			wantError(t, dir, name+": JSON 값은 하나")
		})
	}
	for _, name := range []string{"result.json", "compare.json"} {
		t.Run("verdict/"+name, func(t *testing.T) {
			dir := exampleCopy(t)
			set(t, dir, name, "verdict", "ok")
			wantError(t, dir, "verdict")
		})
	}
	for _, key := range []string{"service", "target_version"} {
		t.Run("empty/"+key, func(t *testing.T) {
			dir := exampleCopy(t)
			for _, name := range []string{"result.json", "compare.json", "suspects.json", "notes.json"} {
				set(t, dir, name, key, "")
			}
			wantError(t, dir, "result.json: service, target_version")
		})
	}
}

func TestBuildNotesDigest(t *testing.T) {
	dir := exampleCopy(t)
	writeFile(t, filepath.Join(dir, "notes.md"), []byte("abc"))
	r, err := report.Build(dir, false)
	if err != nil {
		t.Fatal(err)
	}
	want := report.NotesLink{
		File:   "notes.md",
		SHA256: "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad",
		Size:   3, CheckURL: "https://example.com/checks/1",
	}
	if r.Notes == nil || *r.Notes != want {
		t.Errorf("notes = %+v, want %+v", r.Notes, want)
	}
	if err := os.Remove(filepath.Join(dir, "notes.md")); err != nil {
		t.Fatal(err)
	}
	wantError(t, dir, "notes.md")
}

func TestReportFormatListsReasons(t *testing.T) {
	doc := string(readFile(t, "../docs/report-format.md"))
	for _, reason := range run.Reasons() {
		if !strings.Contains(doc, "\n| `"+string(reason)+"` |") {
			t.Errorf("docs/report-format.md의 이유 표에 %q가 없음", reason)
		}
	}
}

// Reasons에서 빠진 상수는 문서 검사도 지나치므로 run의 선언과 대조한다.
func TestReasonsListsEveryConstant(t *testing.T) {
	files, err := filepath.Glob("../run/*.go")
	if err != nil {
		t.Fatal(err)
	}
	var declared []run.Reason
	for _, path := range files {
		f, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(f, func(n ast.Node) bool {
			spec, ok := n.(*ast.ValueSpec)
			if !ok {
				return true
			}
			if id, ok := spec.Type.(*ast.Ident); ok && id.Name == "Reason" {
				for _, v := range spec.Values {
					value, err := strconv.Unquote(v.(*ast.BasicLit).Value)
					if err != nil {
						t.Fatal(err)
					}
					declared = append(declared, run.Reason(value))
				}
			}
			return true
		})
	}
	got := run.Reasons()
	slices.Sort(got)
	slices.Sort(declared)
	if len(declared) == 0 || !slices.Equal(got, declared) {
		t.Errorf("Reasons() = %v, 선언 = %v", got, declared)
	}
}
