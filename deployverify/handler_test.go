package deployverify

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bot-loop/deploy-check/ghapi"
	"github.com/bot-loop/deploy-check/job"
	"github.com/bot-loop/deploy-check/run"
	"github.com/bot-loop/deploy-check/targets"
)

const (
	demoFile   = "apps/demo/kustomization.yaml"
	ordersFile = "apps/orders/values.yaml"
)

var (
	before = strings.Repeat("a", 40)
	after  = strings.Repeat("b", 40)
	digest = "sha256:" + strings.Repeat("d", 64)
)

type events []byte

func (e events) Load(context.Context, string) ([]byte, error) {
	if e == nil {
		return nil, errors.New("no event")
	}
	return e, nil
}

// files는 "경로@sha"별 내용이다. 없으면 ghapi.ErrNotFound다.
type files struct {
	content map[string]string
	fail    map[string]error
	read    []string
}

func (f *files) ReadFile(_ context.Context, repo, path, sha string) ([]byte, error) {
	f.read = append(f.read, repo+" "+path+" "+sha)
	if err := f.fail[path+"@"+sha]; err != nil {
		return nil, err
	}
	if c, ok := f.content[path+"@"+sha]; ok {
		return []byte(c), nil
	}
	return nil, fmt.Errorf("read: %w", ghapi.ErrNotFound)
}

type jobs struct {
	configs []job.Config
	verdict run.Verdict // 비면 pass
	block   bool        // 첫 실행을 context가 끝날 때까지 붙잡는다
}

func (j *jobs) Run(ctx context.Context, c job.Config) (run.Result, error) {
	j.configs = append(j.configs, c)
	if _, err := job.Manifest(c); err != nil {
		return run.Result{}, err
	}
	res := run.Result{RunID: c.RunID, Service: c.Service, TargetVersion: c.TargetVersion, Verdict: run.Pass}
	if j.verdict != "" {
		res.Verdict = j.verdict
		res.Files = []run.FileResult{{Name: "items.hurl", Verdict: run.Fail}, {Name: "ok.hurl", Verdict: run.Pass}}
	}
	if j.block {
		<-ctx.Done()
		res.Verdict, res.Reason = run.Undecidable, run.Cancelled
	}
	return res, nil
}

func kustomization(tag string) string {
	return "images:\n- {name: ghcr.io/example/demo, newTag: " + tag + "}\n"
}

func values(tag string) string { return "image: {tag: " + tag + ", digest: '" + digest + "'}\n" }

type setup struct {
	handler Handler
	files   *files
	jobs    *jobs
	task    Task
}

func newSetup(t *testing.T) *setup {
	t.Helper()
	rules, err := targets.Load("../targets/testdata/rules.yaml")
	if err != nil {
		t.Fatal(err)
	}
	read := func(name string) []byte {
		data, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	task, err := ParseTask(read("testdata/task.json"))
	if err != nil {
		t.Fatal(err)
	}
	s := &setup{
		files: &files{content: map[string]string{
			demoFile + "@" + before: kustomization("v1"), demoFile + "@" + after: kustomization("v2"),
			ordersFile + "@" + before: values("v1"), ordersFile + "@" + after: values("v2"),
		}, fail: map[string]error{}},
		jobs: &jobs{},
		task: task,
	}
	s.handler = Handler{
		Rules: rules, Events: events(read("testdata/push.json")), Files: s.files, Jobs: s.jobs,
		Image: "deploy-check:ci", Namespace: "deploy-check",
	}
	return s
}

func (s *setup) handle(t *testing.T) Outcome {
	t.Helper()
	out, err := s.handler.Handle(context.Background(), s.task)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func services(results []run.Result) (names []string) {
	for _, r := range results {
		names = append(names, r.Service)
	}
	return names
}

func TestHandlerRunsChangedServices(t *testing.T) {
	s := newSetup(t)
	out := s.handle(t)
	if !slices.Equal(services(out.Results), []string{"demo", "orders"}) || len(out.Ignored) != 0 {
		t.Fatalf("out = %+v", out)
	}
	c := s.jobs.configs[0]
	want := job.Config{
		RunID: c.RunID, Service: "demo", Target: "http://demo.demo.svc:8080", TargetVersion: "v2",
		Image: "deploy-check:ci", Namespace: "deploy-check", BotVersion: "0.2.0", Trigger: "bot", DataScope: "internal",
		Probe:   run.Probe{Path: "/healthz", Header: "X-Demo-Version", Want: "v2", Wait: 5 * time.Minute},
		Timeout: 2 * time.Minute,
	}
	if c != want {
		t.Errorf("config = %+v", c)
	}
	if demo, orders := out.Results[0], out.Results[1]; demo.ConfigSHA != after || demo.ImageDigest != "" ||
		orders.ConfigSHA != after || orders.ImageDigest != digest {
		t.Errorf("results = %+v", out.Results)
	}
}

func TestHandlerUsesRuleValuesInRequests(t *testing.T) {
	s := newSetup(t)
	s.handle(t)
	// 이벤트의 저장소 이름은 대소문자가 다르다. 요청에는 규칙 파일의 값을 쓴다.
	repo := "example/deploy-config "
	want := []string{
		repo + demoFile + " " + after, repo + demoFile + " " + before,
		repo + ordersFile + " " + after, repo + ordersFile + " " + before,
	}
	if !slices.Equal(s.files.read, want) {
		t.Errorf("read = %q", s.files.read)
	}
}

func TestHandlerVersionUnchanged(t *testing.T) {
	s := newSetup(t)
	s.files.content[demoFile+"@"+after] = kustomization("v1") + "replicas: []\n"
	out := s.handle(t)
	want := []targets.Ignored{{Service: "demo", Reason: targets.VersionUnchanged}}
	if !slices.Equal(out.Ignored, want) || !slices.Equal(services(out.Results), []string{"orders"}) {
		t.Errorf("out = %+v", out)
	}
}

func TestHandlerDigestOnlyChangeRuns(t *testing.T) {
	s := newSetup(t)
	s.files.content[ordersFile+"@"+before] = "image: {tag: v2, digest: 'sha256:" + strings.Repeat("c", 64) + "'}\n"
	if out := s.handle(t); !slices.Equal(services(out.Results), []string{"demo", "orders"}) {
		t.Errorf("out = %+v", out)
	}
}

func TestHandlerRemovedAndNewFiles(t *testing.T) {
	s := newSetup(t)
	delete(s.files.content, demoFile+"@"+after)
	delete(s.files.content, ordersFile+"@"+before)
	out := s.handle(t)
	want := []targets.Ignored{{Service: "demo", Reason: targets.Removed}}
	if !slices.Equal(out.Ignored, want) || !slices.Equal(services(out.Results), []string{"orders"}) {
		t.Errorf("out = %+v", out)
	}
}

func TestHandlerIgnoredEvent(t *testing.T) {
	s := newSetup(t)
	s.handler.Events = events(strings.Replace(string(s.handler.Events.(events)), "refs/heads/main", "refs/heads/dev", 1))
	out := s.handle(t)
	want := []targets.Ignored{{Reason: targets.OtherBranch}}
	if !slices.Equal(out.Ignored, want) || len(s.files.read) != 0 || len(s.jobs.configs) != 0 {
		t.Errorf("out = %+v, read = %v", out, s.files.read)
	}
}

// 읽기나 추출에 실패하면 무시하지 않고 오류다. 뒤 서비스의 실패에도 Job을 만들지 않는다.
func assertNoJob(t *testing.T, s *setup, input bool) {
	t.Helper()
	out, err := s.handler.Handle(context.Background(), s.task)
	if err == nil || errors.Is(err, run.ErrInput) != input || len(out.Results) != 0 || len(out.Ignored) != 0 ||
		len(s.jobs.configs) != 0 {
		t.Errorf("out = %+v, err = %v, jobs = %d", out, err, len(s.jobs.configs))
	}
}

func TestHandlerExtractError(t *testing.T) {
	for name, key := range map[string]string{"after": ordersFile + "@" + after, "before": ordersFile + "@" + before} {
		t.Run(name, func(t *testing.T) {
			s := newSetup(t)
			s.files.content[key] = "image: {tag: 1.10}\n"
			assertNoJob(t, s, false)
		})
	}
}

func TestHandlerFileReadError(t *testing.T) {
	for name, key := range map[string]string{"after": ordersFile + "@" + after, "before": ordersFile + "@" + before} {
		t.Run(name, func(t *testing.T) {
			s := newSetup(t)
			s.files.fail[key] = errors.New("500")
			assertNoJob(t, s, false)
		})
	}
}

func TestHandlerEventErrors(t *testing.T) {
	s := newSetup(t)
	s.handler.Events = events(nil)
	assertNoJob(t, s, false)
	s.handler.Events = events("{}")
	assertNoJob(t, s, true)
}

func TestHandlerRejectsInputBeforeReading(t *testing.T) {
	s := newSetup(t)
	s.handler.Image = "deploy-check:latest"
	s.handler.Events = events(nil)
	assertNoJob(t, s, true)
}

func TestHandlerSameTaskSameRunID(t *testing.T) {
	s := newSetup(t)
	first, second := s.handle(t), s.handle(t)
	if first.Results[0].RunID != second.Results[0].RunID || first.Results[0].RunID == first.Results[1].RunID {
		t.Errorf("run ids = %v, %v", first.Results, second.Results)
	}
	s.task.ID = "task-2"
	if other := s.handle(t); other.Results[0].RunID == first.Results[0].RunID {
		t.Error("다른 작업의 run id가 같음")
	}
}

func TestHandlerDeadlineKeepsRemaining(t *testing.T) {
	s := newSetup(t)
	s.jobs.block = true
	s.task.Deadline = time.Now().Add(200 * time.Millisecond)
	out := s.handle(t)
	if len(s.jobs.configs) != 1 || !slices.Equal(services(out.Results), []string{"demo", "orders"}) {
		t.Fatalf("jobs = %d, out = %+v", len(s.jobs.configs), out)
	}
	got := out.Results[1]
	if got.Verdict != run.Undecidable || got.Reason != run.Cancelled || got.TargetVersion != "v2" ||
		got.RunID == "" || got.Target != "http://orders.orders.svc:8080" || got.ImageDigest != digest {
		t.Errorf("result = %+v", got)
	}
}

// slowEvents와 slowFiles는 context가 끝날 때까지 응답하지 않는다.
type slowEvents struct{}

func (slowEvents) Load(ctx context.Context, _ string) ([]byte, error) { return nil, wait(ctx) }

type slowFiles struct{}

func (slowFiles) ReadFile(ctx context.Context, _, _, _ string) ([]byte, error) { return nil, wait(ctx) }

func wait(ctx context.Context) error {
	<-ctx.Done()
	return ctx.Err()
}

func TestHandlerDeadlineBoundsReads(t *testing.T) {
	for name, slow := range map[string]func(*Handler){
		"event": func(h *Handler) { h.Events = slowEvents{} },
		"file":  func(h *Handler) { h.Files = slowFiles{} },
	} {
		t.Run(name, func(t *testing.T) {
			s := newSetup(t)
			slow(&s.handler)
			s.task.Deadline = time.Now().Add(100 * time.Millisecond)
			// deadline이 읽기에 닿지 않으면 이 상한까지 기다린다.
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			out, err := s.handler.Handle(ctx, s.task)
			if !errors.Is(err, context.DeadlineExceeded) || ctx.Err() != nil {
				t.Errorf("err = %v, outer = %v", err, ctx.Err())
			}
			if len(s.jobs.configs) != 0 || len(out.Results) != 0 {
				t.Errorf("jobs = %d, out = %+v", len(s.jobs.configs), out)
			}
		})
	}
}

type lastPass struct{}

func (lastPass) LastPass(string) (string, error) { return "v1", nil }

// demo에만 source_repository를 둔다. api는 관련 PR 계산이 부르는 GitHub이다.
func withSuspects(t *testing.T, s *setup, api http.HandlerFunc) {
	t.Helper()
	srv := httptest.NewServer(api)
	t.Cleanup(srv.Close)
	client, err := ghapi.New(srv.URL, "test-token")
	if err != nil {
		t.Fatal(err)
	}
	s.handler.GitHub, s.handler.History = client, lastPass{}
	s.handler.Rules.Repositories[0].Services[0].SourceRepository = "example/demo"
	s.jobs.verdict = run.Fail
}

func TestHandlerSuspectErrorKeepsVerdict(t *testing.T) {
	s := newSetup(t)
	requests := 0
	withSuspects(t, s, func(w http.ResponseWriter, _ *http.Request) {
		requests++
		w.WriteHeader(http.StatusInternalServerError)
	})
	out := s.handle(t)
	if !slices.Equal(services(out.Results), []string{"demo", "orders"}) || out.Results[0].Verdict != run.Fail ||
		out.Results[0].Reason != "" {
		t.Fatalf("results = %+v", out.Results)
	}
	if len(out.Suspects) != 1 || requests != 1 || out.Suspects[0].Service != "demo" || out.Suspects[0].Err == nil ||
		out.Suspects[0].Reason != run.GitHubAPI {
		t.Errorf("suspects = %+v, requests = %d", out.Suspects, requests)
	}
}

func TestHandlerSuspects(t *testing.T) {
	identical := func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/example/demo/compare/v1...v2" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = fmt.Fprint(w, `{"status":"identical"}`)
	}
	s := newSetup(t)
	withSuspects(t, s, identical)
	out := s.handle(t)
	if len(out.Suspects) != 1 || out.Suspects[0].Err != nil || out.Suspects[0].From != "v1" ||
		out.Suspects[0].To != "v2" || out.Suspects[0].Repository != "example/demo" {
		t.Errorf("suspects = %+v", out.Suspects)
	}
	for name, edit := range map[string]func(*setup){
		"passed":        func(s *setup) { s.jobs.verdict = run.Pass },
		"undecidable":   func(s *setup) { s.jobs.verdict = run.Undecidable },
		"no_repository": func(s *setup) { s.handler.Rules.Repositories[0].Services[0].SourceRepository = "" },
		"no_client":     func(s *setup) { s.handler.GitHub = nil },
	} {
		t.Run(name, func(t *testing.T) {
			s := newSetup(t)
			withSuspects(t, s, identical)
			edit(s)
			if out := s.handle(t); len(out.Suspects) != 0 {
				t.Errorf("suspects = %+v", out.Suspects)
			}
		})
	}
}
