package notes

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bot-loop/deploy-check/merged"
	"github.com/bot-loop/deploy-check/run"
)

func result(verdict run.Verdict) run.Result {
	return run.Result{SchemaVersion: 1, Service: "demo", TargetVersion: "v2", Verdict: verdict}
}

// fixed는 testdata/pulls.json의 PR 목록으로 만든 노트다.
func fixed(t *testing.T) (merged.Range, Notes) {
	t.Helper()
	data, err := os.ReadFile("testdata/pulls.json")
	if err != nil {
		t.Fatal(err)
	}
	var rng merged.Range
	if err := json.Unmarshal(data, &rng); err != nil {
		t.Fatal(err)
	}
	n := Build(defaults(t), rng, result(run.Pass), "https://example.com/runs/1")
	n.Repository = "example/demo"
	return rng, n
}

func TestNotesGolden(t *testing.T) {
	_, n := fixed(t)
	want, err := os.ReadFile("testdata/notes.md")
	if err != nil {
		t.Fatal(err)
	}
	if got := n.Markdown(); got != string(want) {
		t.Errorf("Markdown:\n%s\nwant:\n%s", got, want)
	}
}

func TestBuildKeepsEveryPullRequest(t *testing.T) {
	rng, n := fixed(t)
	var got, want []int
	for _, s := range n.Sections {
		for _, p := range s.PullRequests {
			got = append(got, p.Number)
			if p.Section != s.ID {
				t.Errorf("#%d section = %q, want %q", p.Number, p.Section, s.ID)
			}
		}
	}
	for _, p := range rng.PRs {
		want = append(want, p.Number)
	}
	slices.Sort(got)
	slices.Sort(want)
	if len(want) == 0 || !slices.Equal(got, want) {
		t.Errorf("PR = %v, want %v", got, want)
	}
	if n.RulesDigest != defaults(t).Digest || n.From != "v1" || n.To != "v2" || n.DirectCommits != 1 {
		t.Errorf("notes = %+v", n)
	}
}

func TestBuildOrderAndBody(t *testing.T) {
	at := time.Date(2026, 1, 2, 3, 0, 0, 0, time.UTC)
	rng := merged.Range{From: "v1", To: "v2", PRs: []merged.PR{
		{Number: 9, MergedAt: at.Add(time.Hour)},
		{Number: 8, MergedAt: at},
		{Number: 7, MergedAt: at, Author: "dev-a", Body: strings.Repeat("가", 4001)},
	}}
	n := Build(defaults(t), rng, result(run.Pass), "https://example.com/1")
	items := n.Sections[0].PullRequests
	if len(n.Sections) != 1 || items[0].Number != 7 || items[1].Number != 8 || items[2].Number != 9 {
		t.Fatalf("sections = %+v", n.Sections)
	}
	if items[0].Body != strings.Repeat("가", 4000) || items[0].Author != "dev-a" {
		t.Errorf("item = %d bytes, %q", len(items[0].Body), items[0].Author)
	}
	if strings.Contains(n.Markdown(), "가가") {
		t.Error("본문이 notes.md에 들어감")
	}
}
