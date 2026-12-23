package suspects

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bot-loop/deploy-check/ghapi"
	"github.com/bot-loop/deploy-check/merged"
	"github.com/bot-loop/deploy-check/run"
)

var day = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

func change(number, hour int, files ...string) merged.PR {
	return merged.PR{Number: number, Author: "dev-a", MergedAt: day.Add(time.Duration(hour) * time.Hour), Files: files}
}

func order(prs []ranked) (out []int) {
	for _, p := range prs {
		out = append(out, p.Number)
	}
	return out
}

func TestRank(t *testing.T) {
	for name, tc := range map[string]struct {
		prs  []merged.PR
		want []int
	}{
		"overlap_first": {[]merged.PR{
			change(1, 1, "expect/demo/items.hurl", "expect/demo/orders.hurl"),
			change(2, 2, "expect/demo/items.hurl"),
			change(3, 3, "README.md", "expect/other/items.hurl", "expect/demo/passed.hurl"),
		}, []int{1, 2, 3}},
		"recent_first": {[]merged.PR{change(5, 1), change(4, 3), change(6, 2)}, []int{4, 6, 5}},
		"same_time":    {[]merged.PR{change(8, 1), change(9, 1), change(7, 1)}, []int{9, 8, 7}},
	} {
		t.Run(name, func(t *testing.T) {
			got := rank(tc.prs, "demo", []string{"items.hurl", "orders.hurl"}, nil)
			if !slices.Equal(order(got), tc.want) {
				t.Errorf("order = %v", order(got))
			}
		})
	}
}

func TestRankSuspectPaths(t *testing.T) {
	paths := map[string][]string{"items.hurl": {"internal/items/"}, "passed.hurl": {"internal/orders/"}}
	got := rank([]merged.PR{
		change(1, 1, "internal/items/list.go", "internal/items/get.go"),
		change(2, 2, "internal/orders/create.go", "docs/internal/items/a.md"),
	}, "demo", []string{"items.hurl"}, paths)
	// 실패한 파일 하나는 한 번만 센다.
	if !slices.Equal(order(got), []int{1, 2}) || !slices.Equal(got[0].overlap, []string{"items.hurl"}) ||
		len(got[1].overlap) != 0 {
		t.Errorf("ranked = %+v", got)
	}
}

type testPull struct {
	number             int
	author, authorType string
	merger, mergerType string
	files              []string
}

// api는 커밋마다 PR 하나를 가진 저장소다. 번호가 클수록 늦게 병합됨.
func api(t *testing.T, status string, total int, pulls ...testPull) *ghapi.Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := strings.TrimPrefix(r.URL.Path, "/repos/example/demo")
		body := any(nil)
		if strings.HasPrefix(path, "/compare/") {
			commits := []map[string]string{}
			for _, p := range pulls {
				commits = append(commits, map[string]string{"sha": fmt.Sprintf("c%d", p.number)})
			}
			body = map[string]any{"status": status, "total_commits": max(total, len(commits)), "commits": commits}
		}
		for _, p := range pulls {
			switch path {
			case fmt.Sprintf("/commits/c%d/pulls", p.number):
				body = []any{map[string]any{
					"number": p.number, "title": "title", "html_url": "https://example.invalid",
					"user":      map[string]string{"login": p.author, "type": p.authorType},
					"merged_at": day.Add(time.Duration(p.number) * time.Hour),
					"base":      map[string]any{"repo": map[string]string{"full_name": "example/demo"}},
				}}
			case fmt.Sprintf("/pulls/%d", p.number):
				body = map[string]any{"merged_by": map[string]string{"login": p.merger, "type": p.mergerType}}
			case fmt.Sprintf("/pulls/%d/files", p.number):
				files := []map[string]string{}
				for _, f := range p.files {
					files = append(files, map[string]string{"filename": f})
				}
				body = files
			}
		}
		if body == nil {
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

func query() Query {
	return Query{
		Service: "demo", TargetVersion: "v2", Repository: "example/demo", From: "v1", Failed: []string{"items.hurl"},
	}
}

func find(t *testing.T, c *ghapi.Client) Report {
	t.Helper()
	r, err := Find(context.Background(), c, query())
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestFind(t *testing.T) {
	r := find(t, api(t, "ahead", 0,
		testPull{number: 1, author: "dev-a", authorType: "User", files: []string{"expect/demo/items.hurl"}},
		testPull{number: 2, author: "dev-b", authorType: "User"},
		testPull{number: 3, author: "dev-a", authorType: "User"},
	))
	var numbers []int
	for _, p := range r.PullRequests {
		numbers = append(numbers, p.Number)
	}
	want := []Recipient{{"dev-a", Author, []int{1, 3}}, {"dev-b", Author, []int{2}}}
	if !slices.Equal(numbers, []int{1, 3, 2}) || !reflect.DeepEqual(r.Recipients, want) || r.Reason != "" ||
		r.From != "v1" || r.To != "v2" || r.SchemaVersion != 1 || r.FinishedAt.Before(r.StartedAt) {
		t.Errorf("report = %+v", r)
	}
	data, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{
		`"schema_version":1`, `"target_version":"v2"`, `"direct_commits":0`, `"pull_requests":[{"number":1,`,
		`"merged_at":`, `"overlap":["items.hurl"]`, `"overlap":[]`,
		`"recipients":[{"login":"dev-a","role":"author","pull_requests":[1,3]}`,
	} {
		if !strings.Contains(string(data), field) {
			t.Errorf("%s가 없음: %s", field, data)
		}
	}
}

func TestRecipientsBotAuthor(t *testing.T) {
	r := find(t, api(t, "ahead", 0,
		testPull{number: 1, author: "dev-a", authorType: "User"},
		testPull{number: 2, author: "renovate[bot]", authorType: "Bot", merger: "dev-a", mergerType: "User"},
		testPull{number: 3, author: "renovate[bot]", authorType: "Bot", merger: "dev-b", mergerType: "User"},
	))
	// 작성자이기도 하면 role은 author다.
	want := []Recipient{{"dev-b", Merger, []int{3}}, {"dev-a", Author, []int{2, 1}}}
	if !reflect.DeepEqual(r.Recipients, want) || len(r.PullRequests) != 3 {
		t.Errorf("recipients = %+v", r.Recipients)
	}
}

func TestRecipientsBotMerger(t *testing.T) {
	r := find(t, api(t, "ahead", 0,
		testPull{number: 1, author: "renovate[bot]", authorType: "Bot", merger: "merge-bot[bot]", mergerType: "Bot"},
	))
	if len(r.Recipients) != 0 || len(r.PullRequests) != 1 {
		t.Errorf("report = %+v", r)
	}
}

type history struct {
	version string
	err     error
}

func (h history) LastPass(string) (string, error) { return h.version, h.err }

func TestFindFromAndTo(t *testing.T) {
	c := api(t, "identical", 0)
	q := query()
	q.From, q.History = "", history{version: "v0"}
	q.To = "v3"
	r, err := Find(context.Background(), c, q)
	if err != nil || r.From != "v0" || r.To != "v3" || r.PullRequests == nil || r.Recipients == nil {
		t.Errorf("report = %+v, err = %v", r, err)
	}
}

func TestFindReasons(t *testing.T) {
	noFrom := func(h History) Query {
		q := query()
		q.From, q.History = "", h
		return q
	}
	ahead := api(t, "ahead", 0)
	for name, tc := range map[string]struct {
		client *ghapi.Client
		query  Query
		want   run.Reason
	}{
		"no_history":    {ahead, noFrom(nil), run.NoPreviousPass},
		"no_pass":       {ahead, noFrom(history{}), run.NoPreviousPass},
		"history_error": {ahead, noFrom(history{version: "v1", err: errors.New("broken")}), run.NoPreviousPass},
		"digest_to": {ahead, func() Query {
			q := query()
			q.TargetVersion = "sha256:" + strings.Repeat("a", 64)
			return q
		}(), run.RefInvalid},
		"digest_from": {ahead, noFrom(history{version: "sha256:" + strings.Repeat("a", 64)}), run.RefInvalid},
		"not_ahead":   {api(t, "behind", 0), query(), run.RangeNotAhead},
		"limit":       {api(t, "ahead", 501), query(), run.RangeLimit},
		"api":         {api(t, "ahead", 1), query(), run.GitHubAPI},
	} {
		t.Run(name, func(t *testing.T) {
			r, err := Find(context.Background(), tc.client, tc.query)
			if err == nil || r.Reason != tc.want {
				t.Fatalf("reason = %q, err = %v", r.Reason, err)
			}
			data, err := json.Marshal(r)
			if err != nil || !strings.Contains(string(data), `"pull_requests":[],"recipients":[]`) {
				t.Errorf("report = %s, err = %v", data, err)
			}
		})
	}
}
