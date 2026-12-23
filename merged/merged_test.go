package merged

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/bot-loop/deploy-check/ghapi"
)

// fake는 compare, 커밋의 PR, PR, PR 파일 API를 흉내 낸다.
type fake struct {
	status  string
	commits []string
	total   int // 0이면 len(commits)
	pulls   map[string][]map[string]any
	mergers map[string]map[string]any // "/pulls/{번호}"
	files   map[string][]string       // "/pulls/{번호}/files"
	renamed map[string]string         // 이름을 바꾼 파일의 이전 이름
	fail    string                    // 이 경로로 끝나는 요청은 500
	paths   []string
}

// page는 GitHub처럼 per_page만큼 자른다. per_page가 없으면 compare의 상한 250개다.
func page[T any](r *http.Request, all []T) []T {
	size, err := strconv.Atoi(r.URL.Query().Get("per_page"))
	if err != nil {
		size = 250
	}
	n, err := strconv.Atoi(r.URL.Query().Get("page"))
	if err != nil {
		n = 1
	}
	start := min((n-1)*size, len(all))
	return all[start:min(start+size, len(all))]
}

func (f *fake) client(t *testing.T) *ghapi.Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := strings.TrimPrefix(r.URL.EscapedPath(), "/repos/example/demo")
		f.paths = append(f.paths, path)
		if f.fail != "" && strings.HasSuffix(path, f.fail) {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		var body any
		switch {
		case strings.HasPrefix(path, "/compare/"):
			list := []map[string]string{}
			for _, sha := range page(r, f.commits) {
				list = append(list, map[string]string{"sha": sha})
			}
			total := f.total
			if total == 0 {
				total = len(f.commits)
			}
			body = map[string]any{"status": f.status, "total_commits": total, "commits": list}
		case strings.HasPrefix(path, "/commits/"):
			sha := strings.TrimSuffix(strings.TrimPrefix(path, "/commits/"), "/pulls")
			body = page(r, append([]map[string]any{}, f.pulls[sha]...))
		case strings.HasSuffix(path, "/files"):
			list := []map[string]string{}
			for _, name := range page(r, f.files[path]) {
				item := map[string]string{"filename": name}
				if old := f.renamed[name]; old != "" {
					item["previous_filename"] = old
				}
				list = append(list, item)
			}
			body = list
		case f.mergers[path] != nil:
			body = map[string]any{"merged_by": f.mergers[path]}
		default:
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if err := json.NewEncoder(w).Encode(body); err != nil {
			t.Error(err)
		}
	}))
	t.Cleanup(srv.Close)
	c, err := ghapi.New(srv.URL, "test-token")
	if err != nil {
		t.Fatal(err)
	}
	return c
}

var day = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

// pr은 커밋의 PR API가 싣는 항목이다. hour가 0보다 작으면 병합되지 않은 PR이다.
func pr(number, hour int, login, kind string) map[string]any {
	p := map[string]any{
		"number": number, "title": fmt.Sprintf("title %d", number), "body": "body",
		"html_url": fmt.Sprintf("https://github.com/example/demo/pull/%d", number),
		"user":     map[string]string{"login": login, "type": kind},
		"labels":   []map[string]string{{"name": "bug"}},
		"base":     map[string]any{"repo": map[string]string{"full_name": "Example/Demo"}},
	}
	if hour >= 0 {
		p["merged_at"] = day.Add(time.Duration(hour) * time.Hour)
	}
	return p
}

func between(t *testing.T, f *fake, o Options) Range {
	t.Helper()
	got, err := Between(context.Background(), f.client(t), "example/demo", "v1", "v2", o)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func numbers(r Range) (out []int) {
	for _, p := range r.PRs {
		out = append(out, p.Number)
	}
	return out
}

func TestBetween(t *testing.T) {
	other := pr(9, 1, "dev-z", "User")
	other["base"] = map[string]any{"repo": map[string]string{"full_name": "upstream/demo"}}
	f := &fake{status: "ahead", commits: []string{"c1", "c2", "c3"},
		pulls: map[string][]map[string]any{
			"c1": {pr(12, 2, "dev-a", "User"), other},
			"c2": {pr(12, 2, "dev-a", "User")},
			"c3": {pr(11, 1, "renovate", "Bot")},
		},
		mergers: map[string]map[string]any{"/pulls/11": {"login": "dev-b", "type": "User"}},
		files:   map[string][]string{"/pulls/12/files": {"a.go"}},
	}
	got := between(t, f, Options{WithFiles: true})
	if !slices.Equal(numbers(got), []int{11, 12}) || got.DirectCommits != 0 || got.From != "v1" || got.To != "v2" {
		t.Fatalf("range = %+v", got)
	}
	bot, user := got.PRs[0], got.PRs[1]
	if !bot.Bot || bot.MergedBy != "dev-b" || user.Bot || user.MergedBy != "" || user.Author != "dev-a" ||
		user.Title != "title 12" || user.URL != "https://github.com/example/demo/pull/12" ||
		!slices.Equal(user.Labels, []string{"bug"}) || !slices.Equal(user.Files, []string{"a.go"}) ||
		!user.MergedAt.Equal(day.Add(2*time.Hour)) {
		t.Errorf("prs = %+v", got.PRs)
	}
	f.paths = nil
	between(t, f, Options{})
	if slices.ContainsFunc(f.paths, func(p string) bool { return strings.HasSuffix(p, "/files") }) {
		t.Errorf("WithFiles가 아닌데 파일을 읽음: %v", f.paths)
	}
}

func TestBetweenRenamedFile(t *testing.T) {
	f := &fake{status: "ahead", commits: []string{"c1"},
		pulls:   map[string][]map[string]any{"c1": {pr(12, 2, "dev-a", "User")}},
		files:   map[string][]string{"/pulls/12/files": {"b.go", "c.go"}},
		renamed: map[string]string{"b.go": "a.go"},
	}
	got := between(t, f, Options{WithFiles: true})
	if len(got.PRs) != 1 || !slices.Equal(got.PRs[0].Files, []string{"b.go", "a.go", "c.go"}) {
		t.Errorf("prs = %+v", got.PRs)
	}
}

func TestBetweenReadsAllPages(t *testing.T) {
	f := &fake{status: "ahead", pulls: map[string][]map[string]any{}, files: map[string][]string{}}
	for i := range 260 {
		f.commits = append(f.commits, fmt.Sprintf("c%d", i))
	}
	f.pulls["c259"] = []map[string]any{pr(1, 1, "dev-a", "User")}
	for i := range 150 {
		f.files["/pulls/1/files"] = append(f.files["/pulls/1/files"], fmt.Sprintf("f%d", i))
	}
	got := between(t, f, Options{WithFiles: true})
	if len(got.PRs) != 1 || len(got.PRs[0].Files) != 150 || got.PRs[0].FilesTruncated || got.DirectCommits != 259 {
		t.Errorf("prs = %d, direct = %d", len(got.PRs), got.DirectCommits)
	}

	// 상한에 닿은 파일 목록은 믿지 않는다.
	for i := range maxFiles - 150 {
		f.files["/pulls/1/files"] = append(f.files["/pulls/1/files"], fmt.Sprintf("g%d", i))
	}
	got = between(t, f, Options{WithFiles: true})
	if len(got.PRs) != 1 || got.PRs[0].Files != nil || !got.PRs[0].FilesTruncated {
		t.Errorf("files = %d", len(got.PRs[0].Files))
	}

	// 전체 수보다 적게 읽히면 오류다.
	f.total = 300
	if _, err := Between(context.Background(), f.client(t), "example/demo", "v1", "v2", Options{}); err == nil {
		t.Error("모자란 커밋 목록을 받아들임")
	}
}

func TestBetweenSkipsOpenPullRequests(t *testing.T) {
	f := &fake{status: "ahead", commits: []string{"c1"},
		pulls: map[string][]map[string]any{"c1": {pr(3, -1, "dev-a", "User")}}}
	if got := between(t, f, Options{}); len(got.PRs) != 0 || got.DirectCommits != 1 {
		t.Errorf("range = %+v", got)
	}
}

func TestBetweenDirectCommits(t *testing.T) {
	f := &fake{status: "ahead", commits: []string{"c1", "c2", "c3"},
		pulls: map[string][]map[string]any{"c2": {pr(1, 1, "dev-a", "User")}}}
	if got := between(t, f, Options{}); got.DirectCommits != 2 || len(got.PRs) != 1 {
		t.Errorf("range = %+v", got)
	}
}

func TestBetweenStatus(t *testing.T) {
	for status, want := range map[string]error{"behind": ErrNotAhead, "diverged": ErrNotAhead, "identical": nil} {
		t.Run(status, func(t *testing.T) {
			f := &fake{status: status, commits: []string{"c1"},
				pulls: map[string][]map[string]any{"c1": {pr(1, 1, "dev-a", "User")}}}
			got, err := Between(context.Background(), f.client(t), "example/demo", "v1", "v2", Options{})
			if !errors.Is(err, want) || len(got.PRs) != 0 || got.DirectCommits != 0 || len(f.paths) != 1 {
				t.Errorf("range = %+v, err = %v, paths = %v", got, err, f.paths)
			}
		})
	}
	f := &fake{status: "unknown"}
	if _, err := Between(context.Background(), f.client(t), "example/demo", "v1", "v2", Options{}); err == nil {
		t.Error("모르는 status를 받아들임")
	}
}

func TestBetweenCommitLimit(t *testing.T) {
	f := &fake{status: "ahead", total: maxCommits + 1, commits: []string{"c1"}}
	_, err := Between(context.Background(), f.client(t), "example/demo", "v1", "v2", Options{})
	if !errors.Is(err, ErrLimit) || len(f.paths) != 1 {
		t.Errorf("err = %v, requests = %d", err, len(f.paths))
	}
	f = &fake{status: "ahead"}
	for i := range maxCommits {
		f.commits = append(f.commits, fmt.Sprintf("c%d", i))
	}
	if got := between(t, f, Options{}); got.DirectCommits != maxCommits {
		t.Errorf("direct = %d", got.DirectCommits)
	}
}

func TestBetweenPartialError(t *testing.T) {
	for name, fail := range map[string]string{
		"compare": "/compare/v1...v2", "commit_pulls": "/commits/c2/pulls",
		"merged_by": "/pulls/2", "files": "/pulls/1/files",
	} {
		t.Run(name, func(t *testing.T) {
			f := &fake{status: "ahead", commits: []string{"c1", "c2"}, fail: fail,
				pulls: map[string][]map[string]any{
					"c1": {pr(1, 1, "dev-a", "User")}, "c2": {pr(2, 2, "renovate", "Bot")},
				},
				mergers: map[string]map[string]any{"/pulls/2": {"login": "dev-b", "type": "User"}},
			}
			got, err := Between(context.Background(), f.client(t), "example/demo", "v1", "v2", Options{WithFiles: true})
			if err == nil || len(got.PRs) != 0 {
				t.Errorf("range = %+v, err = %v", got, err)
			}
		})
	}
}

func TestBetweenEscapesRefs(t *testing.T) {
	f := &fake{status: "identical"}
	if _, err := Between(context.Background(), f.client(t), "example/demo", "release/1", "v2", Options{}); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(f.paths, []string{"/compare/release%2F1...v2"}) {
		t.Errorf("paths = %v", f.paths)
	}
}

func TestBetweenRejectsInput(t *testing.T) {
	f := &fake{status: "identical"}
	c := f.client(t)
	for _, tc := range [][3]string{
		{"example", "v1", "v2"}, {"example/..", "v1", "v2"}, {"a/b/c", "v1", "v2"},
		{"example/demo", "v1...v0", "v2"}, {"example/demo", "v1", "-x"}, {"example/demo", "v1?a=b", "v2"},
		{"example/demo", "v1", "sha256:abc"}, {"example/demo", "", "v2"},
		{"example/demo", "v1", strings.Repeat("a", 201)},
	} {
		if _, err := Between(context.Background(), c, tc[0], tc[1], tc[2], Options{}); err == nil {
			t.Errorf("%v를 받아들임", tc)
		}
	}
	if len(f.paths) != 0 {
		t.Errorf("paths = %v", f.paths)
	}
}
