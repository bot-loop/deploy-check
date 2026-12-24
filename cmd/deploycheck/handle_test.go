package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/scheme"

	"github.com/bot-loop/deploy-check/deployverify"
	"github.com/bot-loop/deploy-check/job"
	"github.com/bot-loop/deploy-check/run"
	"github.com/bot-loop/deploy-check/runid"
	"github.com/bot-loop/deploy-check/runrecord"
	"github.com/bot-loop/deploy-check/suspects"
)

type handleEnv struct {
	args         []string
	out          string
	env          map[string]string
	github, kube int
}

// newHandleEnv는 demo의 태그가 v1에서 v2로 바뀐 저장소와 Job 생성을 거부하는 클러스터를 만든다.
func newHandleEnv(t *testing.T) *handleEnv {
	t.Helper()
	t.Setenv("KUBERNETES_SERVICE_HOST", "")
	e := &handleEnv{out: t.TempDir()}
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		e.github++
		tag := "v2"
		if strings.HasPrefix(r.URL.Query().Get("ref"), "a") {
			tag = "v1"
		}
		if strings.Contains(r.URL.Path, "orders") {
			_, _ = fmt.Fprint(w, "image: {tag: v1}\n")
			return
		}
		_, _ = fmt.Fprintf(w, "images:\n- {name: ghcr.io/example/demo, newTag: %s}\n", tag)
	}))
	t.Cleanup(gh.Close)
	kubeconfig := jobServer(t, &e.kube)
	e.env = map[string]string{"GITHUB_TOKEN": "t", "GITHUB_API_URL": gh.URL}
	e.args = []string{
		"--task", "../../deployverify/testdata/task.json", "--event", "../../deployverify/testdata/push.json",
		"--rules", "../../targets/testdata/rules.yaml", "--image", "deploy-check:ci",
		"--context", "c", "--kubeconfig", kubeconfig, "--out", e.out,
	}
	return e
}

func (e *handleEnv) invoke(extra ...string) call {
	var stdout, stderr bytes.Buffer
	code := handleCommand(context.Background(), append(e.args, extra...),
		func(k string) string { return e.env[k] }, &stdout, &stderr)
	return call{code, stdout.String(), stderr.String()}
}

// stale은 이전 실행이 남긴 통과 결과를 흉내 낸다.
func (e *handleEnv) stale(t *testing.T, service string) string {
	t.Helper()
	path := filepath.Join(e.out, service, "result.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`{"verdict":"pass"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestHandleCommandRecordsResult(t *testing.T) {
	e := newHandleEnv(t)
	orders := e.stale(t, "orders")
	got := e.invoke()
	if got.code != 3 || e.kube != 1 || !strings.Contains(got.stdout, "ignored: orders: version_unchanged") ||
		!strings.Contains(got.stdout, "service: demo\nverdict: undecidable (job_create)") {
		t.Fatalf("got = %+v, kube = %d", got, e.kube)
	}
	data, err := os.ReadFile(filepath.Join(e.out, "demo", "result.json"))
	if err != nil {
		t.Fatal(err)
	}
	var res run.Result
	if err := json.Unmarshal(data, &res); err != nil || res.ConfigSHA != strings.Repeat("b", 40) || res.TargetVersion != "v2" {
		t.Errorf("result = %+v, err = %v", res, err)
	}
	spans, err := os.ReadFile(filepath.Join(e.out, "demo", "spans.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"bot.id":"deploy-verify"`, `"bot.trigger":"bot"`, `"bot.task_key":"demo@v2"`} {
		if !strings.Contains(string(spans), want) {
			t.Errorf("span에 %s가 없음: %s", want, spans)
		}
	}
	if _, err := os.Stat(orders); !os.IsNotExist(err) {
		t.Errorf("무시한 서비스의 이전 결과가 남음: %v", err)
	}
}

func TestHandleCommandInputErrors(t *testing.T) {
	bad := filepath.Join(t.TempDir(), "task.json")
	if err := os.WriteFile(bad, []byte(`{"bot_id":"review-bot"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, edit := range map[string]func(*handleEnv) call{
		"bad_task":     func(e *handleEnv) call { return e.invoke("--task", bad) },
		"missing_task": func(e *handleEnv) call { return e.invoke("--task", bad+".none") },
		"bad_rules":    func(e *handleEnv) call { return e.invoke("--rules", bad) },
		"bad_image":    func(e *handleEnv) call { return e.invoke("--image", "deploy-check") },
		"no_context":   func(e *handleEnv) call { return e.invoke("--context", "") },
		"no_token":     func(e *handleEnv) call { delete(e.env, "GITHUB_TOKEN"); return e.invoke() },
		"no_image":     func(e *handleEnv) call { return e.invoke("--image", "") },
		"argument":     func(e *handleEnv) call { return e.invoke("extra") },
		"bad_event":    func(e *handleEnv) call { return e.invoke("--event", bad) },
	} {
		t.Run(name, func(t *testing.T) {
			e := newHandleEnv(t)
			if got := edit(e); got.code != 2 || e.github != 0 || e.kube != 0 {
				t.Errorf("got = %+v, github = %d, kube = %d", got, e.github, e.kube)
			}
		})
	}
}

func TestHandleCommandUnreadable(t *testing.T) {
	e := newHandleEnv(t)
	demo := e.stale(t, "demo")
	got := e.invoke("--event", filepath.Join(t.TempDir(), "none"))
	if _, err := os.Stat(demo); got.code != 3 || e.kube != 0 || !os.IsNotExist(err) {
		t.Errorf("got = %+v, kube = %d, stat = %v", got, e.kube, err)
	}
}

// failingJobServer는 만든 Job이 failed 파일의 실패로 끝난 것처럼 응답하는 클러스터다.
func failingJobServer(t *testing.T, failed string) string {
	t.Helper()
	var created batchv1.Job
	flags := map[string]string{}
	return kubeServer(t, func(w http.ResponseWriter, r *http.Request) {
		reply := func(v any) {
			w.Header().Set("Content-Type", "application/json")
			if err := json.NewEncoder(w).Encode(v); err != nil {
				t.Error(err)
			}
		}
		switch {
		case r.Method == http.MethodPost:
			body, err := io.ReadAll(r.Body)
			if err == nil {
				// 클라이언트는 내장 리소스를 protobuf로 보낸다.
				_, _, err = scheme.Codecs.UniversalDeserializer().Decode(body, nil, &created)
			}
			if err != nil {
				t.Error(err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			args := created.Spec.Template.Spec.Containers[0].Args
			for i := range len(args) - 1 {
				flags[args[i]] = args[i+1]
			}
			created.TypeMeta = metav1.TypeMeta{APIVersion: "batch/v1", Kind: "Job"}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusCreated)
			if err := json.NewEncoder(w).Encode(created); err != nil {
				t.Error(err)
			}
		case r.Method == http.MethodDelete:
			reply(metav1.Status{TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Status"}, Status: metav1.StatusSuccess})
		case strings.HasSuffix(r.URL.Path, "/log"):
			data, err := json.Marshal(run.Result{
				SchemaVersion: 1, RunID: runid.ID(flags["--run-id"]), Service: "demo", Target: flags["--target"],
				TargetVersion: flags["--target-version"], SuiteDigest: "sha256:0", ExpectedSource: "human", Verdict: run.Fail,
				Files: []run.FileResult{{Name: failed, Verdict: run.Fail}},
			})
			if err != nil {
				t.Error(err)
			}
			_, _ = fmt.Fprintf(w, "%s%s\n", job.ResultPrefix, data)
		case strings.HasSuffix(r.URL.Path, "/pods"):
			reply(corev1.PodList{
				TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "PodList"},
				Items: []corev1.Pod{{
					ObjectMeta: metav1.ObjectMeta{Name: "dc-pod"},
					Status: corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{{
						Name: "deploycheck", State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: 1}},
					}}},
				}},
			})
		default:
			done := created.DeepCopy()
			done.Status.Conditions = []batchv1.JobCondition{{Type: batchv1.JobFailed, Status: corev1.ConditionTrue}}
			reply(done)
		}
	})
}

// failedHandle은 passed가 통과한 기록이 있는 demo를 image로 배포해 확인이 실패한 handle의 출력과 suspects.json을 돌려준다.
// image는 kustomize images 항목에서 name 뒤의 필드다.
func failedHandle(t *testing.T, passed, image string) (*handleEnv, call, suspects.Report) {
	t.Helper()
	e := newHandleEnv(t)
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/repos/example/demo/"):
			suspectAPI(w, r)
		case strings.Contains(r.URL.Path, "orders"):
			_, _ = fmt.Fprint(w, "image: {tag: v1}\n")
		default:
			fields := image
			if strings.HasPrefix(r.URL.Query().Get("ref"), "a") {
				fields = "newTag: v1"
			}
			_, _ = fmt.Fprintf(w, "images:\n- {name: ghcr.io/example/demo, %s}\n", fields)
		}
	}))
	t.Cleanup(gh.Close)
	e.env["GITHUB_API_URL"] = gh.URL
	// 통과한 기록만 남긴다. handle은 result.json을 지우고 spans.jsonl은 둔다.
	if err := save(filepath.Join(e.out, "demo"), runrecord.Run{
		BotVersion: "0.2.0", Trigger: "bot", DataScope: "internal", TargetVersion: passed,
		Result: run.Result{
			SchemaVersion: 1, Service: "demo", TargetVersion: passed, Verdict: run.Pass,
			SuiteDigest: "sha256:0", ExpectedSource: "human",
		},
	}); err != nil {
		t.Fatal(err)
	}

	got := e.invoke("--rules", "../../deploy/targets.example.yaml",
		"--kubeconfig", failingJobServer(t, "items.hurl"))
	data, err := os.ReadFile(filepath.Join(e.out, "demo", suspectsFile))
	if err != nil {
		t.Fatalf("%v\n%+v", err, got)
	}
	var report suspects.Report
	if err := json.Unmarshal(data, &report); err != nil {
		t.Fatal(err)
	}
	return e, got, report
}

// 명령이 만든 처리기는 실패한 서비스의 관련 PR을 <out>의 이전 통과부터 계산해 저장한다.
func TestHandleCommandSavesSuspects(t *testing.T) {
	_, got, report := failedHandle(t, "v1", "newTag: v2")
	if got.code != exitFail {
		t.Fatalf("got = %+v", got)
	}
	if report.Reason != "" || report.From != "v1" || report.To != "v2" || len(report.PullRequests) != 2 ||
		report.PullRequests[0].Number != 9 {
		t.Errorf("report = %+v", report)
	}
}

// 다이제스트 버전은 suspects.json에 ref_invalid로 남고 확인의 판정과 종료 코드를 바꾸지 않는다.
func TestHandleRefInvalidMatchesDesign(t *testing.T) {
	digest := "sha256:" + strings.Repeat("a", 64)
	for name, tc := range map[string]struct{ from, to, image string }{
		"deployed":      {"v1", digest, "digest: '" + digest + "'"},
		"previous_pass": {digest, "v2", "newTag: v2"},
	} {
		t.Run(name, func(t *testing.T) {
			e, got, report := failedHandle(t, tc.from, tc.image)
			if got.code != exitFail || !strings.Contains(got.stdout, "service: demo\nverdict: fail") {
				t.Errorf("got = %+v", got)
			}
			if report.Reason != run.RefInvalid || report.From != tc.from || report.To != tc.to || len(report.PullRequests) != 0 {
				t.Errorf("report = %+v", report)
			}
			var res run.Result
			if err := json.Unmarshal([]byte(readResult(t, filepath.Join(e.out, "demo"))), &res); err != nil ||
				res.Verdict != run.Fail || res.TargetVersion != tc.to {
				t.Errorf("result = %+v, err = %v", res, err)
			}
		})
	}
	assertDoc(t, "../../docs/design/v0.2.md", "| `handle`의 버전이 커밋·태그 이름이 아님(다이제스트 버전) | "+
		"`suspects.json`에 `ref_invalid`. 확인의 판정과 종료 코드는 그대로 |")
}

func TestReportExitCode(t *testing.T) {
	task := deployverify.Task{BotVersion: "0.2.0", Trigger: "bot", DataScope: "internal"}
	result := func(v run.Verdict) run.Result {
		r := run.Result{Service: "s-" + string(v), TargetVersion: "v2", Verdict: v, SuiteDigest: "sha256:0", ExpectedSource: "human"}
		if v == run.Undecidable {
			r.Reason = run.Cancelled
		}
		return r
	}
	for want, verdicts := range map[int][]run.Verdict{
		exitPass:        {run.Pass},
		exitUndecidable: {run.Pass, run.Undecidable},
		exitFail:        {run.Undecidable, run.Fail, run.Pass},
	} {
		var o deployverify.Outcome
		for _, v := range verdicts {
			o.Results = append(o.Results, result(v))
		}
		var buf bytes.Buffer
		if got := report(task, "", o, t.TempDir(), &buf, &buf); got != want {
			t.Errorf("%v: code = %d, want %d\n%s", verdicts, got, want, buf.String())
		}
	}
	// 저장하지 못하면 판정보다 앞선다.
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	o := deployverify.Outcome{Results: []run.Result{result(run.Fail)}}
	if got := report(task, "", o, file, &buf, &buf); got != exitRecord {
		t.Errorf("code = %d\n%s", got, buf.String())
	}
}

// demo의 Job 생성이 거부되면 판정 불가라 관련 PR을 계산하지 않는다. 이전 실행의 suspects.json은 지운다.
func TestHandleCommandRemovesStaleSuspects(t *testing.T) {
	e := newHandleEnv(t)
	stale := filepath.Join(e.out, "demo", suspectsFile)
	e.stale(t, "demo")
	if err := os.WriteFile(stale, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	got := e.invoke("--rules", "../../deploy/targets.example.yaml")
	if _, err := os.Stat(stale); !os.IsNotExist(err) || strings.Contains(got.stdout, "suspects:") {
		t.Errorf("got = %+v, stat = %v", got, err)
	}
}

func TestReportSavesSuspects(t *testing.T) {
	task := deployverify.Task{BotVersion: "0.2.0", Trigger: "bot", DataScope: "internal"}
	o := deployverify.Outcome{
		Results: []run.Result{{Service: "demo", TargetVersion: "v2", Verdict: run.Fail, SuiteDigest: "sha256:0", ExpectedSource: "human"}},
		Suspects: []deployverify.Suspects{{
			Report: suspects.Report{Service: "demo", TargetVersion: "v2", Reason: run.GitHubAPI},
			Err:    errors.New("500"),
		}},
	}
	out := t.TempDir()
	var buf bytes.Buffer
	if got := report(task, ruleVersion(nil), o, out, &buf, &buf); got != exitFail {
		t.Fatalf("code = %d\n%s", got, buf.String())
	}
	_, span := lastSpan(t, filepath.Join(out, "demo"))
	data, err := os.ReadFile(filepath.Join(out, "demo", suspectsFile))
	if err != nil || !strings.Contains(string(data), `"reason": "github_api"`) ||
		span["bot.deploy_check.kind"] != "suspects" || !strings.Contains(buf.String(), "suspects: 500") {
		t.Errorf("data = %s, span = %v, err = %v\n%s", data, span, err, buf.String())
	}

	// suspects.json을 저장하지 못하면 판정보다 앞선다.
	blocked := t.TempDir()
	if err := os.MkdirAll(filepath.Join(blocked, "demo", suspectsFile, "x"), 0o750); err != nil {
		t.Fatal(err)
	}
	if got := report(task, ruleVersion(nil), o, blocked, &buf, &buf); got != exitRecord {
		t.Errorf("code = %d", got)
	}
}
