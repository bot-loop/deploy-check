package run

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestWriteResult(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "out")
	for _, verdict := range []Verdict{Pass, Fail} {
		if err := WriteResult(dir, Result{SchemaVersion: 1, Verdict: verdict, Files: []FileResult{}}); err != nil {
			t.Fatal(err)
		}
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
	if got["verdict"] != "fail" || got["schema_version"] != 1.0 || got["files"] == nil {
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
	if err := WriteResult(dir, Result{}); err != nil {
		t.Fatal(err)
	}
	if err := RemoveResult(dir); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "result.json")); !os.IsNotExist(err) {
		t.Fatalf("result remains: %v", err)
	}
}
