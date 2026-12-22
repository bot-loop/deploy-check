//go:build hurl

package report_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/bot-loop/deploy-check/compare"
	"github.com/bot-loop/deploy-check/demo"
	"github.com/bot-loop/deploy-check/ghapi"
	"github.com/bot-loop/deploy-check/merged"
	"github.com/bot-loop/deploy-check/notes"
	"github.com/bot-loop/deploy-check/report"
	"github.com/bot-loop/deploy-check/run"
	"github.com/bot-loop/deploy-check/suspects"
)

func demoURL(t *testing.T, version string, m demo.Mutation) string {
	t.Helper()
	srv := httptest.NewServer(demo.New(version, m))
	t.Cleanup(srv.Close)
	return srv.URL
}

// fakeGitHub는 PR 둘(하나는 봇이 엶)과 PR 없는 커밋 하나가 있는 v1...v2 범위다.
func fakeGitHub(t *testing.T) *ghapi.Client {
	t.Helper()
	pull := func(number int, title, login, kind string) map[string]any {
		return map[string]any{
			"number": number, "title": title, "html_url": "https://github.com/example/demo/pull/1",
			"user": map[string]string{"login": login, "type": kind}, "merged_at": "2026-01-02T01:00:00Z",
			"base": map[string]any{"repo": map[string]string{"full_name": "example/demo"}},
		}
	}
	bot := pull(12, "fix: 상품 목록 응답 정리", "update-bot", "Bot")
	bot["merged_by"] = map[string]string{"login": "dev-b", "type": "User"}
	bodies := map[string]any{
		"/compare/v1...v2": map[string]any{
			"status": "ahead", "total_commits": 3,
			"commits": []map[string]string{{"sha": "c1"}, {"sha": "c2"}, {"sha": "c3"}},
		},
		"/commits/c1/pulls": []any{pull(11, "feat: 주문 거부 사유 추가", "dev-a", "User")},
		"/commits/c2/pulls": []any{bot},
		"/commits/c3/pulls": []any{},
		"/pulls/12":         bot,
		"/pulls/11/files":   []map[string]string{{"filename": "internal/orders/create.go"}},
		"/pulls/12/files":   []map[string]string{{"filename": "internal/items/list.go"}},
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, ok := bodies[strings.TrimPrefix(r.URL.Path, "/repos/example/demo")]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_ = json.NewEncoder(w).Encode(body)
	}))
	t.Cleanup(srv.Close)
	c, err := ghapi.New(srv.URL, "test-token")
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func save(t *testing.T, dir, name string, v any) {
	t.Helper()
	pending, err := run.PrepareJSON(dir, name, v)
	if err != nil {
		t.Fatal(err)
	}
	if err := pending.Commit(); err != nil {
		t.Fatal(err)
	}
}

// shape는 JSON의 경로마다 나온 타입을 모은다. 배열의 요소는 한 경로로 합치고 값은 버린다.
func shape(t *testing.T, data []byte) map[string]map[string]bool {
	t.Helper()
	var doc any
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	out := map[string]map[string]bool{}
	var walk func(path string, v any)
	walk = func(path string, v any) {
		kind := "null"
		switch v := v.(type) {
		case map[string]any:
			kind = "object"
			for k, child := range v {
				walk(path+"."+k, child)
			}
		case []any:
			kind = "array"
			for _, child := range v {
				walk(path+"[]", child)
			}
		case string:
			kind = "string"
		case float64:
			kind = "number"
		case bool:
			kind = "bool"
		}
		if out[path] == nil {
			out[path] = map[string]bool{}
		}
		out[path][kind] = true
	}
	walk("$", doc)
	return out
}

func TestHurlExampleShape(t *testing.T) {
	ctx, dir := context.Background(), t.TempDir()
	mutation, err := demo.ParseMutation("field-items")
	if err != nil {
		t.Fatal(err)
	}
	candidate := demoURL(t, "v2", mutation)

	res, err := run.Run(ctx, run.Config{
		Suite: "../mutate/testdata/suite/demo", Target: candidate,
		HurlPath: "hurl", Timeout: time.Minute,
	})
	if err != nil {
		t.Fatal(err)
	}
	res.TargetVersion = "v2" // run 명령도 실행 뒤에 채움
	save(t, dir, "result.json", res)

	requests, err := compare.LoadRequests("../compare/testdata/requests/demo.yaml")
	if err != nil {
		t.Fatal(err)
	}
	compared, err := compare.Run(ctx, compare.Config{
		Primary: demoURL(t, "v1", demo.Mutation{}), Secondary: demoURL(t, "v1", demo.Mutation{}), Candidate: candidate,
		TargetVersion: "v2", Requests: requests, Repeat: 3, Timeout: time.Minute, AllowWrites: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	save(t, dir, "compare.json", compared)

	github := fakeGitHub(t)
	var failed []string
	for _, f := range res.Files {
		if f.Verdict == run.Fail {
			failed = append(failed, f.Name)
		}
	}
	found, err := suspects.Find(ctx, github, suspects.Query{
		Service: res.Service, TargetVersion: res.TargetVersion, Repository: "example/demo", From: "v1",
		Failed: failed, Paths: map[string][]string{"items.hurl": {"internal/items/"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	save(t, dir, "suspects.json", found)

	changes, err := merged.Between(ctx, github, "example/demo", "v1", "v2", merged.Options{})
	if err != nil {
		t.Fatal(err)
	}
	rules, err := notes.LoadRules("")
	if err != nil {
		t.Fatal(err)
	}
	n := notes.Build(rules, changes, res, "https://example.com/checks/1")
	n.Repository = "example/demo"
	save(t, dir, "notes.json", n)
	writeFile(t, filepath.Join(dir, "notes.md"), []byte(n.Markdown()))

	r, err := report.Build(dir, true)
	if err != nil {
		t.Fatal(err)
	}
	if r.Verdict != run.Fail {
		t.Fatalf("verdict = %q, expect = %+v", r.Verdict, r.Expect)
	}
	data, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	example, err := os.ReadFile(examplePath)
	if err != nil {
		t.Fatal(err)
	}
	got, want := shape(t, data), shape(t, example)
	for path, kinds := range got {
		if !reflect.DeepEqual(kinds, want[path]) {
			t.Errorf("%s: 실제 %v, 예시 %v", path, kinds, want[path])
		}
	}
	for path, kinds := range want {
		if got[path] == nil {
			t.Errorf("%s: 예시 %v가 실제에 없음", path, kinds)
		}
	}
}
