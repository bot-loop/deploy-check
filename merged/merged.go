// Package merged는 두 버전 사이에 병합된 PR 목록을 GitHub API로 읽는다.
package merged

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/bot-loop/deploy-check/ghapi"
)

const (
	perPage = 100
	// maxCommits는 커밋마다 요청을 한 번씩 보내 시간당 요청 상한을 다 쓰는 일을 막는다.
	maxCommits = 500
	// maxFiles는 PR 파일 목록 API가 싣는 상한이다.
	maxFiles = 3000
)

var (
	// ErrNotAhead는 to가 from보다 앞서지 않는 것이다(behind, diverged).
	ErrNotAhead = errors.New("to가 from보다 앞서지 않음")
	// ErrLimit은 커밋이 상한을 넘는 것이다.
	ErrLimit = errors.New("커밋이 상한을 넘음")
)

var (
	repoPattern = regexp.MustCompile(`^[A-Za-z0-9-]+/[A-Za-z0-9_.-]+$`)
	refPattern  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]{0,199}$`)
)

// PR은 병합된 PR 하나다.
type PR struct {
	Number   int
	Title    string
	Body     string
	URL      string
	Author   string
	Bot      bool   // user.type이 Bot
	MergedBy string // Bot일 때만 채움. 병합한 계정도 봇이면 비움
	MergedAt time.Time
	Labels   []string
	Files    []string // WithFiles일 때만. 이름을 바꾼 파일은 이전 이름도 담음
	// FilesTruncated는 파일이 상한에 닿아 Files를 비운 것이다.
	FilesTruncated bool
}

// Range는 from 다음부터 to까지의 변경이다.
type Range struct {
	From, To      string
	PRs           []PR // 병합 시각 오름차순
	DirectCommits int  // PR 없이 들어온 커밋 수
}

// Options는 Between이 더 읽을 것이다.
type Options struct{ WithFiles bool }

// CheckRepo는 repo가 API 경로에 넣을 수 있는 <소유자/저장소>인지 본다.
func CheckRepo(repo string) error {
	if _, name, _ := strings.Cut(repo, "/"); !repoPattern.MatchString(repo) || name == "." || name == ".." {
		return fmt.Errorf("저장소 %q는 <소유자/저장소> 형식이어야 함", repo)
	}
	return nil
}

// CheckRef는 ref가 API 경로에 넣을 수 있는 버전인지 본다.
func CheckRef(ref string) error {
	if !refPattern.MatchString(ref) || strings.Contains(ref, "..") {
		return fmt.Errorf("버전 %q는 커밋이나 태그 이름이어야 함", ref)
	}
	return nil
}

type account struct {
	Login string `json:"login"`
	Type  string `json:"type"`
}

type pull struct {
	Number   int        `json:"number"`
	Title    string     `json:"title"`
	Body     string     `json:"body"`
	URL      string     `json:"html_url"`
	User     account    `json:"user"`
	MergedAt *time.Time `json:"merged_at"`
	MergedBy account    `json:"merged_by"`
	Labels   []struct {
		Name string `json:"name"`
	} `json:"labels"`
	Base struct {
		Repo struct {
			FullName string `json:"full_name"`
		} `json:"repo"`
	} `json:"base"`
}

// Between은 repo의 from...to에 병합된 PR을 돌려준다. 하나라도 읽지 못하면 목록 없이 오류다.
func Between(ctx context.Context, c *ghapi.Client, repo, from, to string, o Options) (Range, error) {
	if err := errors.Join(CheckRepo(repo), CheckRef(from), CheckRef(to)); err != nil {
		return Range{}, err
	}
	base := "/repos/" + repo
	shas, err := commits(ctx, c, base+"/compare/"+url.PathEscape(from)+"..."+url.PathEscape(to))
	if err != nil {
		return Range{}, err
	}
	out := Range{From: from, To: to}
	seen := map[int]bool{}
	for _, sha := range shas {
		pulls, err := list[pull](ctx, c, base+"/commits/"+url.PathEscape(sha)+"/pulls", 0)
		if err != nil {
			return Range{}, err
		}
		direct := true
		for _, p := range pulls {
			if p.MergedAt == nil || !strings.EqualFold(p.Base.Repo.FullName, repo) {
				continue
			}
			direct = false
			if seen[p.Number] {
				continue
			}
			seen[p.Number] = true
			pr, err := detail(ctx, c, base+"/pulls/"+strconv.Itoa(p.Number), p, o)
			if err != nil {
				return Range{}, err
			}
			out.PRs = append(out.PRs, pr)
		}
		if direct {
			out.DirectCommits++
		}
	}
	slices.SortFunc(out.PRs, func(a, b PR) int {
		return cmp.Or(a.MergedAt.Compare(b.MergedAt), cmp.Compare(a.Number, b.Number))
	})
	return out, nil
}

// commits는 compare API의 커밋 id를 마지막 페이지까지 읽는다. 페이지 인자가 없으면 250개에서 잘린다.
func commits(ctx context.Context, c *ghapi.Client, path string) ([]string, error) {
	var shas []string
	for page := 1; ; page++ {
		var body struct {
			Status  string `json:"status"`
			Total   int    `json:"total_commits"`
			Commits []struct {
				SHA string `json:"sha"`
			} `json:"commits"`
		}
		if err := get(ctx, c, path, page, &body); err != nil {
			return nil, err
		}
		switch body.Status {
		case "ahead":
		case "identical":
			return nil, nil
		case "behind", "diverged":
			return nil, fmt.Errorf("%w: %s", ErrNotAhead, body.Status)
		default:
			return nil, fmt.Errorf("GET %s: 모르는 status %q", path, body.Status)
		}
		if body.Total > maxCommits {
			return nil, fmt.Errorf("%w: %d개, 상한 %d개", ErrLimit, body.Total, maxCommits)
		}
		for _, commit := range body.Commits {
			shas = append(shas, commit.SHA)
		}
		if len(shas) >= body.Total {
			return shas, nil
		}
		if len(body.Commits) == 0 {
			return nil, fmt.Errorf("GET %s: 커밋 %d개 가운데 %d개만 읽힘", path, body.Total, len(shas))
		}
	}
}

// detail은 목록 응답의 p에 없는 값을 더 읽어 PR을 만든다.
func detail(ctx context.Context, c *ghapi.Client, path string, p pull, o Options) (PR, error) {
	pr := PR{
		Number: p.Number, Title: p.Title, Body: p.Body, URL: p.URL,
		Author: p.User.Login, Bot: p.User.Type == "Bot", MergedAt: *p.MergedAt,
	}
	for _, l := range p.Labels {
		pr.Labels = append(pr.Labels, l.Name)
	}
	if pr.Bot {
		// 목록 응답에는 merged_by가 없다.
		var full pull
		if err := get(ctx, c, path, 0, &full); err != nil {
			return PR{}, err
		}
		if full.MergedBy.Type != "Bot" {
			pr.MergedBy = full.MergedBy.Login
		}
	}
	if !o.WithFiles {
		return pr, nil
	}
	files, err := list[struct {
		Filename string `json:"filename"`
		Previous string `json:"previous_filename"` // 이름을 바꾼 파일만
	}](ctx, c, path+"/files", maxFiles)
	if err != nil {
		return PR{}, err
	}
	if len(files) >= maxFiles {
		pr.FilesTruncated = true
		return pr, nil
	}
	for _, f := range files {
		pr.Files = append(pr.Files, f.Filename)
		if f.Previous != "" {
			pr.Files = append(pr.Files, f.Previous)
		}
	}
	return pr, nil
}

// list는 배열 응답을 마지막 페이지까지 읽는다. limit이 0보다 크면 그 수에서 멈춘다.
func list[T any](ctx context.Context, c *ghapi.Client, path string, limit int) ([]T, error) {
	var out []T
	for page := 1; ; page++ {
		var items []T
		if err := get(ctx, c, path, page, &items); err != nil {
			return nil, err
		}
		out = append(out, items...)
		if len(items) < perPage || (limit > 0 && len(out) >= limit) {
			return out, nil
		}
	}
}

// get은 path의 JSON을 out에 읽는다. page가 0이면 페이지 인자를 붙이지 않는다.
// ghapi.Client의 기준 주소 아래를 읽는 Raw를 쓴다. 이 API들은 raw 형식을 청해도 JSON을 돌려준다.
func get(ctx context.Context, c *ghapi.Client, path string, page int, out any) error {
	query := url.Values{}
	if page > 0 {
		query.Set("per_page", strconv.Itoa(perPage))
		query.Set("page", strconv.Itoa(page))
	}
	data, err := c.Raw(ctx, path, query)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("GET %s: %w", path, err)
	}
	return nil
}
