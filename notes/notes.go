// Package notes는 두 버전 사이의 PR을 규칙으로 분류해 배포 노트를 만든다. 분류에 모델을 쓰지 않는다.
package notes

import (
	"cmp"
	"slices"

	"github.com/bot-loop/deploy-check/merged"
	"github.com/bot-loop/deploy-check/run"
	"github.com/bot-loop/deploy-check/summary"
)

const (
	schemaVersion = 1
	// maxBody는 notes.json에 싣는 PR 본문의 글자 수 상한이다.
	maxBody = 4000
	// DefaultServerURL은 PR 링크의 기준 주소다.
	DefaultServerURL = "https://github.com"
)

// Notes는 notes.json의 내용이다.
type Notes struct {
	SchemaVersion int       `json:"schema_version"`
	Service       string    `json:"service"`
	TargetVersion string    `json:"target_version"`
	Repository    string    `json:"repository"`
	From          string    `json:"from"`
	To            string    `json:"to"`
	Check         Check     `json:"check"`
	Sections      []Section `json:"sections"` // PR이 있는 절만
	DirectCommits int       `json:"direct_commits"`
	RulesDigest   string    `json:"rules_digest"`
	// Summary는 summarize 명령이 채운다. 근거를 검사한 모델 문장이다.
	Summary *summary.Summary `json:"summary,omitempty"`
	// ServerURL은 PR 링크의 기준 주소다. 비면 DefaultServerURL이다.
	ServerURL string `json:"-"`
}

// Check는 배포한 버전의 확인 결과다.
type Check struct {
	Verdict run.Verdict `json:"verdict"`
	URL     string      `json:"url"`
}

// Section은 노트의 절 하나다.
type Section struct {
	ID           string        `json:"id"`
	Title        string        `json:"title"`
	PullRequests []PullRequest `json:"pull_requests"`
}

// PullRequest는 노트의 PR 항목이다. Body는 notes.md에 넣지 않는다.
type PullRequest struct {
	Number  int    `json:"number"`
	Title   string `json:"title"`
	Section string `json:"section"`
	Author  string `json:"author"`
	Body    string `json:"body"`
}

// Build는 rng의 모든 PR을 절 하나에 넣는다. 절 안의 순서는 병합 시각, 번호 오름차순이다.
// Repository와 ServerURL은 호출한 쪽이 채운다.
func Build(r Rules, rng merged.Range, res run.Result, checkURL string) Notes {
	n := Notes{
		SchemaVersion: schemaVersion, Service: res.Service, TargetVersion: res.TargetVersion,
		From: rng.From, To: rng.To, Check: Check{Verdict: res.Verdict, URL: checkURL},
		Sections: []Section{}, DirectCommits: rng.DirectCommits, RulesDigest: r.Digest,
	}
	prs := slices.Clone(rng.PRs)
	slices.SortFunc(prs, func(a, b merged.PR) int {
		return cmp.Or(a.MergedAt.Compare(b.MergedAt), cmp.Compare(a.Number, b.Number))
	})
	bySection := map[string][]PullRequest{}
	for _, p := range prs {
		id := classify(r, p)
		bySection[id] = append(bySection[id], PullRequest{
			Number: p.Number, Title: p.Title, Section: id, Author: p.Author, Body: truncate(p.Body, maxBody),
		})
	}
	for _, s := range r.Sections {
		if items := bySection[s.ID]; len(items) > 0 {
			n.Sections = append(n.Sections, Section{ID: s.ID, Title: s.Title, PullRequests: items})
		}
	}
	return n
}

// truncate는 s를 글자 limit개까지 남긴다.
func truncate(s string, limit int) string {
	count := 0
	for i := range s {
		if count == limit {
			return s[:i]
		}
		count++
	}
	return s
}
