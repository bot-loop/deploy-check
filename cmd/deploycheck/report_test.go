package main

import (
	"os"
	"path/filepath"
	"testing"
)

func reportDir(t *testing.T, verdict string) string {
	t.Helper()
	dir := t.TempDir()
	result := `{"schema_version":1,"service":"demo","target_version":"v2","verdict":"` + verdict + `"}`
	if err := os.WriteFile(filepath.Join(dir, "result.json"), []byte(result), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestReportCommand(t *testing.T) {
	for _, tc := range []struct {
		name, verdict string
		flags         []string
		code          int
		stdout        string
	}{
		{"pass", "pass", nil, exitPass, "report: pass\n"},
		{"fail", "fail", nil, exitFail, "report: fail\n"},
		{"undecidable", "undecidable", nil, exitUndecidable, "report: undecidable\n"},
		{"require_compare", "pass", []string{"--require-compare"}, exitUndecidable, "report: undecidable (compare_missing)\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := reportDir(t, tc.verdict)
			code, stdout, stderr := runDispatch(append([]string{"report", "--out", dir}, tc.flags...))
			if code != tc.code || stdout != tc.stdout {
				t.Errorf("code = %d, stdout = %q, stderr = %q", code, stdout, stderr)
			}
			if _, err := os.Stat(filepath.Join(dir, "report.json")); err != nil {
				t.Error(err)
			}
			if _, err := os.Stat(filepath.Join(dir, "spans.jsonl")); err == nil {
				t.Error("report가 span을 남김")
			}
		})
	}
}

func TestReportCommandErrors(t *testing.T) {
	t.Run("input_removes_old_report", func(t *testing.T) {
		dir := reportDir(t, "pass")
		if code, _, stderr := runDispatch([]string{"report", "--out", dir}); code != exitPass {
			t.Fatalf("code = %d, stderr = %q", code, stderr)
		}
		if err := os.WriteFile(filepath.Join(dir, "compare.json"), []byte("{"), 0o600); err != nil {
			t.Fatal(err)
		}
		if code, _, _ := runDispatch([]string{"report", "--out", dir}); code != exitUsage {
			t.Errorf("code = %d", code)
		}
		if _, err := os.Stat(filepath.Join(dir, "report.json")); !os.IsNotExist(err) {
			t.Errorf("이전 report.json이 남음: %v", err)
		}
	})
	t.Run("argument", func(t *testing.T) {
		if code, _, _ := runDispatch([]string{"report", "extra"}); code != exitUsage {
			t.Errorf("code = %d", code)
		}
	})
	t.Run("save", func(t *testing.T) {
		dir := reportDir(t, "pass")
		// 읽기만 되는 디렉터리에는 임시 파일을 만들 수 없다.
		if err := os.Chmod(dir, 0o500); err != nil { //nolint:gosec // 디렉터리는 실행 권한이 있어야 읽힘
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(dir, 0o700) }) //nolint:gosec // 임시 디렉터리를 지울 수 있게 되돌림
		code, stdout, _ := runDispatch([]string{"report", "--out", dir})
		if code != exitRecord || stdout != "" {
			t.Errorf("code = %d, stdout = %q", code, stdout)
		}
	})
}
