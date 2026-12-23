// Package suspects는 실패한 배포 확인의 관련 PR을 정렬하고 알림 대상을 계산한다. 알림은 보내지 않는다.
package suspects

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/bot-loop/deploy-check/ghapi"
	"github.com/bot-loop/deploy-check/merged"
	"github.com/bot-loop/deploy-check/run"
)

const schemaVersion = 1

// Query는 실패한 확인 하나다.
type Query struct {
	Service       string
	TargetVersion string
	Repository    string // 코드 저장소 <소유자/저장소>
	From          string // 비면 History에서 찾음
	To            string // 비면 TargetVersion
	History       History
	Failed        []string            // 실패한 기대값 파일 이름
	Paths         map[string][]string // 규칙 파일의 suspect_paths
}

// Report는 suspects.json의 내용이다.
type Report struct {
	SchemaVersion int           `json:"schema_version"`
	Service       string        `json:"service"`
	TargetVersion string        `json:"target_version"`
	Repository    string        `json:"repository"`
	From          string        `json:"from"`
	To            string        `json:"to"`
	Reason        run.Reason    `json:"reason,omitempty"` // 계산하지 못했을 때만
	DirectCommits int           `json:"direct_commits"`
	PullRequests  []PullRequest `json:"pull_requests"`
	Recipients    []Recipient   `json:"recipients"`
	StartedAt     time.Time     `json:"-"`
	FinishedAt    time.Time     `json:"-"`
	// Truncated는 파일 목록이 상한에 닿아 겹침 없음으로 처리한 PR 번호다.
	Truncated []int `json:"-"`
}

// PullRequest는 정렬한 관련 PR 하나다.
type PullRequest struct {
	Number   int       `json:"number"`
	Title    string    `json:"title"`
	URL      string    `json:"url"`
	Author   string    `json:"author"`
	MergedAt time.Time `json:"merged_at"`
	Overlap  []string  `json:"overlap"` // PR의 파일이 겹치는 실패한 기대값 파일
}

// Recipient의 Role.
const (
	Author = "author"
	Merger = "merger" // 봇이 연 PR을 병합한 사람
)

// Recipient는 알림 대상 하나다.
type Recipient struct {
	Login        string `json:"login"`
	Role         string `json:"role"`
	PullRequests []int  `json:"pull_requests"`
}

// Find는 q의 버전 범위에서 관련 PR과 알림 대상을 계산한다.
// 계산하지 못하면 Reason을 채우고 두 목록이 빈 Report와 오류를 함께 돌려준다.
func Find(ctx context.Context, c *ghapi.Client, q Query) (r Report, err error) {
	r = Report{
		SchemaVersion: schemaVersion, Service: q.Service, TargetVersion: q.TargetVersion, Repository: q.Repository,
		From: q.From, To: cmp.Or(q.To, q.TargetVersion), PullRequests: []PullRequest{}, Recipients: []Recipient{},
		StartedAt: time.Now().UTC(),
	}
	defer func() { r.FinishedAt = time.Now().UTC() }()

	if r.From == "" && q.History != nil {
		if r.From, err = q.History.LastPass(q.Service); err != nil {
			r.Reason = run.NoPreviousPass
			return r, fmt.Errorf("이전 통과 읽기: %w", err)
		}
	}
	if r.From == "" {
		r.Reason = run.NoPreviousPass
		return r, errors.New("이전 통과가 없음")
	}
	// 다이제스트만 있는 버전은 compare API의 ref가 아니다.
	if err := errors.Join(merged.CheckRef(r.From), merged.CheckRef(r.To)); err != nil {
		r.Reason = run.RefInvalid
		return r, err
	}
	changes, err := merged.Between(ctx, c, q.Repository, r.From, r.To, merged.Options{WithFiles: true})
	switch {
	case errors.Is(err, merged.ErrNotAhead):
		r.Reason = run.RangeNotAhead
	case errors.Is(err, merged.ErrLimit):
		r.Reason = run.RangeLimit
	case err != nil:
		r.Reason = run.GitHubAPI
	}
	if err != nil {
		return r, err
	}
	for _, p := range changes.PRs {
		if p.FilesTruncated {
			r.Truncated = append(r.Truncated, p.Number)
		}
	}
	r.DirectCommits = changes.DirectCommits
	ranked := rank(changes.PRs, q.Service, q.Failed, q.Paths)
	for _, p := range ranked {
		r.PullRequests = append(r.PullRequests, PullRequest{
			Number: p.Number, Title: p.Title, URL: p.URL, Author: p.Author, MergedAt: p.MergedAt, Overlap: p.overlap,
		})
	}
	r.Recipients = recipients(ranked)
	return r, nil
}

type ranked struct {
	merged.PR
	overlap []string
}

// rank는 겹침 수가 많은 것, 병합이 늦은 것, 번호가 큰 것 순으로 정렬한다.
func rank(prs []merged.PR, service string, failed []string, paths map[string][]string) []ranked {
	out := make([]ranked, 0, len(prs))
	for _, p := range prs {
		r := ranked{PR: p, overlap: []string{}}
		for _, name := range failed {
			if slices.ContainsFunc(p.Files, func(file string) bool {
				return file == "expect/"+service+"/"+name ||
					slices.ContainsFunc(paths[name], func(prefix string) bool { return strings.HasPrefix(file, prefix) })
			}) {
				r.overlap = append(r.overlap, name)
			}
		}
		out = append(out, r)
	}
	slices.SortFunc(out, func(a, b ranked) int {
		return cmp.Or(
			cmp.Compare(len(b.overlap), len(a.overlap)),
			b.MergedAt.Compare(a.MergedAt),
			cmp.Compare(b.Number, a.Number),
		)
	})
	return out
}

// recipients는 정렬한 순서로 작성자를 중복 없이 모은다. 작성자가 봇이면 병합한 사람이고, 둘 다 봇이면 뺀다.
func recipients(prs []ranked) []Recipient {
	out := []Recipient{}
	for _, p := range prs {
		login, role := p.Author, Author
		if p.Bot {
			login, role = p.MergedBy, Merger
		}
		if login == "" {
			continue
		}
		i := slices.IndexFunc(out, func(r Recipient) bool { return r.Login == login })
		if i < 0 {
			out = append(out, Recipient{Login: login, Role: role})
			i = len(out) - 1
		}
		if role == Author {
			out[i].Role = Author
		}
		out[i].PullRequests = append(out[i].PullRequests, p.Number)
	}
	return out
}
