package run

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeResult(t *testing.T, dir string, r Result) {
	t.Helper()
	p, err := PrepareResult(dir, r)
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Commit(); err != nil {
		t.Fatal(err)
	}
}

func TestWriteResult(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "out")
	for _, verdict := range []Verdict{Pass, Fail} {
		writeResult(t, dir, Result{SchemaVersion: 1, Verdict: verdict, TargetVersion: "v2", Files: []FileResult{}})
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "result.json" {
		t.Fatalf("entries = %v", entries)
	}
	path := filepath.Join(dir, "result.json")
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %v", info.Mode())
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	if got["verdict"] != "fail" || got["schema_version"] != 1.0 || got["target_version"] != "v2" || got["files"] == nil {
		t.Fatalf("result = %s", data)
	}
	if _, ok := got["reason"]; ok {
		t.Fatalf("empty reason written: %s", data)
	}
}

func TestRemoveResult(t *testing.T) {
	dir := t.TempDir()
	if err := RemoveResult(dir); err != nil {
		t.Fatalf("missing result: %v", err)
	}
	writeResult(t, dir, Result{})
	if err := RemoveResult(dir); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "result.json")); !os.IsNotExist(err) {
		t.Fatalf("result remains: %v", err)
	}
}

func TestPendingResult(t *testing.T) {
	dir := t.TempDir()
	p, err := PrepareResult(dir, Result{Verdict: Pass})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "result.json")); !os.IsNotExist(err) {
		t.Fatalf("result exists before commit: %v", err)
	}
	if err := p.Discard(); err != nil {
		t.Fatal(err)
	}
	assertEntries := func(want ...string) {
		t.Helper()
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != len(want) {
			t.Fatalf("entries = %v, want %v", entries, want)
		}
	}
	assertEntries()

	if p, err = PrepareResult(dir, Result{Verdict: Pass}); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "result.json", "keep"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := p.Commit(); err == nil {
		t.Fatal("commit onto a directory must fail")
	}
	assertEntries("result.json")
}

func TestResultConfigFields(t *testing.T) {
	for want, r := range map[bool]Result{true: {ImageDigest: "sha256:1", ConfigSHA: "abc"}, false: {}} {
		data, err := json.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		for _, field := range []string{`"image_digest":"sha256:1"`, `"config_sha":"abc"`} {
			if strings.Contains(string(data), field) != want {
				t.Errorf("%s: %s", field, data)
			}
		}
		if !want && (strings.Contains(string(data), "image_digest") || strings.Contains(string(data), "config_sha")) {
			t.Errorf("빈 값이 남음: %s", data)
		}
	}
}

func TestPrepareJSON(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "out")
	if err := RemoveFile(dir, "compare.json"); err != nil {
		t.Fatalf("없는 파일 삭제: %v", err)
	}
	p, err := PrepareJSON(dir, "compare.json", map[string]int{"a": 1})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "compare.json")
	if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("Commit 전에 파일이 있음: %v", err)
	}
	if err := p.Commit(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "{\n  \"a\": 1\n}\n" {
		t.Fatalf("data = %q, err = %v", data, err)
	}
	if err := RemoveFile(dir, "compare.json"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("삭제되지 않음: %v", err)
	}
}
