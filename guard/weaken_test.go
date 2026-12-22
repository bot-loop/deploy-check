package guard

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func fixture(t *testing.T, name, side string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "weaken", name, side+".hurl"))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestFindWeakenings(t *testing.T) {
	const file = "expect/demo/a.hurl"
	w := func(line int, kind, before, after string) Weakening {
		return Weakening{Path: file, Line: line, Kind: kind, Before: before, After: after}
	}
	cases := map[string][]Weakening{
		"request_removed": {w(4, kindRequestRemoved, "GET {{base_url}}/items/999", "")},
		"status_changed":  {w(1, kindStatusChanged, "200", "201")},
		"status_widened":  {w(1, kindStatusWidened, "200", "*"), w(4, kindStatusWidened, "404", "")},
		"assert_removed":  {w(4, kindAssertRemoved, `jsonpath "$.total" == 3`, `jsonpath "$.total" exists`)},
		"duration_relaxed": {
			w(4, kindDurationRelaxed, "duration < 1000", "duration < 5000"),
		},
		"option_added": {w(3, kindOptionAdded, "", "delay: 5s")},
		"unreadable":   {w(3, kindUnreadable, "", "허용하지 않는 줄 \"```\"")},
		"strengthened": nil,
		"moved":        nil,
		"comment_only": nil,
	}
	for name, want := range cases {
		t.Run(name, func(t *testing.T) {
			got := FindWeakenings([]FileChange{{Path: file, Before: fixture(t, name, "before"), After: fixture(t, name, "after")}})
			if !slices.Equal(got, want) {
				t.Fatalf("got %+v, want %+v", got, want)
			}
		})
	}
	t.Run("file_removed", func(t *testing.T) {
		got := FindWeakenings([]FileChange{
			{Path: file, Before: []byte("x")},
			{Path: "expect/demo/meta.yaml", Before: []byte("x")},
			{Path: "expect/demo/note.txt", Before: []byte("x")},
		})
		want := []Weakening{{Path: file, Kind: kindFileRemoved}, {Path: "expect/demo/meta.yaml", Kind: kindFileRemoved}}
		if !slices.Equal(got, want) {
			t.Fatalf("got %+v", got)
		}
	})
}

func TestFindWeakeningsAsserts(t *testing.T) {
	const head = "GET {{base_url}}/a\nHTTP 200\n[Asserts]\n"
	cases := map[string]struct {
		before, after string
		want          []string
	}{
		"one of two same asserts removed": {"body exists\nbody exists\n", "body exists\n", []string{kindAssertRemoved}},
		"inclusive bound":                 {"duration < 1000\n", "duration <= 1000\n", []string{kindDurationRelaxed}},
		"equal bound rewritten":           {"duration <= 999\n", "duration < 1000\n", nil},
		"tighter bound removed":           {"duration < 500\nduration < 1000\n", "duration < 1000\n", []string{kindDurationRelaxed}},
		"duration removed":                {"duration < 500\n", "body exists\n", []string{kindAssertRemoved}},
		"tighter added next to looser":    {"duration < 1000\n", "duration < 2000\nduration < 500\n", nil},
	}
	for name, c := range cases {
		got := FindWeakenings([]FileChange{{Path: "a.hurl", Before: []byte(head + c.before), After: []byte(head + c.after)}})
		var kinds []string
		for _, w := range got {
			kinds = append(kinds, w.Kind)
		}
		if !slices.Equal(kinds, c.want) {
			t.Errorf("%s: %+v", name, got)
		}
	}
}
