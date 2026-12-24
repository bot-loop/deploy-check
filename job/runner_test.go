package job

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/fake"
	"k8s.io/client-go/rest"
	k8stesting "k8s.io/client-go/testing"

	"github.com/bot-loop/deploy-check/run"
)

// api는 Job 하나를 다루는 가짜 API 서버다. 로그 해석을 실제 클라이언트로 확인한다.
type api struct {
	mu        sync.Mutex
	existing  *batchv1.Job // 만들기 전부터 있는 Job
	condition batchv1.JobConditionType
	reason    string
	pods      []corev1.Pod
	log       string
	getStatus int    // 0이 아니면 Job 조회가 이 상태로 실패
	onGet     func() // Job 조회 때 실행
	logStatus int
	// createStatus가 0이 아니면 생성이 이 상태로 실패. createApplied면 Job은 생긴다.
	createStatus  int
	createApplied bool
	onCreate      func() // Job 생성 때 응답하기 전에 실행

	created []string
	deletes []metav1.DeleteOptions
}

func terminated(code int32) corev1.Pod {
	return corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "dc-pod"},
		Status: corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{{
			Name: container, State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: code}},
		}}},
	}
}

func result(verdict run.Verdict, mutate ...func(*run.Result)) string {
	res := run.Result{
		SchemaVersion: 1, RunID: testID, Service: "demo", Target: "http://demo.demo.svc:8080", TargetVersion: "v2",
		SuiteDigest: "sha256:abc", ExpectedSource: "human", Verdict: verdict, VersionChecked: true,
	}
	for _, m := range mutate {
		m(&res)
	}
	data, err := json.Marshal(res)
	if err != nil {
		panic(err)
	}
	return ResultPrefix + string(data) + "\n"
}

// done은 code로 끝나고 log를 남긴 Job이다.
func done(condition batchv1.JobConditionType, code int32, log string) *api {
	return &api{condition: condition, pods: []corev1.Pod{terminated(code)}, log: log}
}

func (a *api) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	defer a.mu.Unlock()
	reply := func(status int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(v)
	}
	fail := func(status int, reason metav1.StatusReason) {
		reply(status, metav1.Status{
			TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Status"},
			Status:   metav1.StatusFailure, Code: int32(status), Reason: reason, Message: string(reason),
		})
	}
	const jobs = "/apis/batch/v1/namespaces/deploy-check/jobs"
	const pods = "/api/v1/namespaces/deploy-check/pods"
	switch {
	case r.Method == http.MethodPost && r.URL.Path == jobs:
		var j batchv1.Job
		if err := json.NewDecoder(r.Body).Decode(&j); err != nil {
			fail(http.StatusBadRequest, metav1.StatusReasonBadRequest)
			return
		}
		if a.onCreate != nil {
			a.onCreate()
		}
		if a.existing != nil {
			fail(http.StatusConflict, metav1.StatusReasonAlreadyExists)
			return
		}
		if a.createStatus != 0 {
			if a.createApplied {
				a.existing = &j
			}
			fail(a.createStatus, metav1.StatusReasonInternalError)
			return
		}
		a.created = append(a.created, j.Name)
		a.existing = &j
		reply(http.StatusCreated, j)
	case r.Method == http.MethodGet && r.URL.Path == jobs+"/dc-"+testID:
		if a.onGet != nil {
			a.onGet()
		}
		if a.getStatus != 0 {
			fail(a.getStatus, metav1.StatusReasonInternalError)
			return
		}
		if a.existing == nil {
			fail(http.StatusNotFound, metav1.StatusReasonNotFound)
			return
		}
		j := a.existing.DeepCopy()
		j.TypeMeta = metav1.TypeMeta{APIVersion: "batch/v1", Kind: "Job"}
		if a.condition != "" {
			j.Status.Conditions = []batchv1.JobCondition{{Type: a.condition, Status: corev1.ConditionTrue, Reason: a.reason}}
		}
		reply(http.StatusOK, j)
	case r.Method == http.MethodDelete && r.URL.Path == jobs+"/dc-"+testID:
		var o metav1.DeleteOptions
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &o)
		a.deletes = append(a.deletes, o)
		reply(http.StatusOK, metav1.Status{TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Status"}, Status: metav1.StatusSuccess})
	case r.Method == http.MethodGet && r.URL.Path == pods:
		if r.URL.Query().Get("labelSelector") != "batch.kubernetes.io/job-name=dc-"+testID {
			fail(http.StatusBadRequest, metav1.StatusReasonBadRequest)
			return
		}
		reply(http.StatusOK, corev1.PodList{TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "PodList"}, Items: a.pods})
	case r.Method == http.MethodGet && r.URL.Path == pods+"/dc-pod/log":
		if a.logStatus != 0 {
			fail(a.logStatus, metav1.StatusReasonInternalError)
			return
		}
		_, _ = io.WriteString(w, a.log)
	default:
		fail(http.StatusNotFound, metav1.StatusReasonNotFound)
	}
}

func (a *api) client(t *testing.T) kubernetes.Interface {
	t.Helper()
	srv := httptest.NewServer(a)
	t.Cleanup(srv.Close)
	client, err := kubernetes.NewForConfig(&rest.Config{
		Host: srv.URL, QPS: -1,
		ContentConfig: rest.ContentConfig{ContentType: "application/json", AcceptContentTypes: "application/json"},
	})
	if err != nil {
		t.Fatal(err)
	}
	return client
}

func runJob(ctx context.Context, t *testing.T, client kubernetes.Interface) run.Result {
	t.Helper()
	res, err := Runner{Client: client, Poll: time.Millisecond}.Run(ctx, config())
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func (a *api) run(t *testing.T) run.Result {
	t.Helper()
	return runJob(context.Background(), t, a.client(t))
}

func wantVerdict(t *testing.T, res run.Result, verdict run.Verdict, reason run.Reason) {
	t.Helper()
	if res.Verdict != verdict || res.Reason != reason {
		t.Fatalf("verdict = %s (%s) %s, want %s (%s)", res.Verdict, res.Reason, res.Detail, verdict, reason)
	}
}

func TestRunnerPass(t *testing.T) {
	a := done(batchv1.JobComplete, 0, "deploycheck: note\n"+result(run.Pass))
	res := a.run(t)
	wantVerdict(t, res, run.Pass, "")
	if !res.VersionChecked || res.SuiteDigest != "sha256:abc" || res.CleanupError != "" || len(a.created) != 1 || len(a.deletes) != 1 {
		t.Errorf("result = %+v, created = %v, deletes = %d", res, a.created, len(a.deletes))
	}
}

func TestRunnerFailedJobWithFailResult(t *testing.T) {
	res := done(batchv1.JobFailed, 1, result(run.Fail)).run(t)
	wantVerdict(t, res, run.Fail, "")
}

func TestRunnerKeepsJobUndecidable(t *testing.T) {
	log := result(run.Undecidable, func(r *run.Result) { r.Reason = run.VersionMismatch })
	wantVerdict(t, done(batchv1.JobFailed, 3, log).run(t), run.Undecidable, run.VersionMismatch)
}

func TestRunnerCompleteWithoutResult(t *testing.T) {
	for name, log := range map[string]string{
		"none":      "ok\n",
		"not_json":  ResultPrefix + "{\n",
		"indented":  " " + result(run.Pass),
		"too_large": result(run.Pass) + strings.Repeat("x", maxLog),
	} {
		t.Run(name, func(t *testing.T) {
			a := done(batchv1.JobComplete, 0, log)
			wantVerdict(t, a.run(t), run.Undecidable, run.JobResult)
			if len(a.deletes) != 1 {
				t.Errorf("deletes = %d", len(a.deletes))
			}
		})
	}
}

func TestRunnerRejectsTwoResultLines(t *testing.T) {
	a := done(batchv1.JobComplete, 0, result(run.Pass)+result(run.Pass))
	wantVerdict(t, a.run(t), run.Undecidable, run.JobResult)
}

func TestRunnerRejectsOtherRunResult(t *testing.T) {
	for name, mutate := range map[string]func(*run.Result){
		"run_id":         func(r *run.Result) { r.RunID = "ffffffffffffffff" },
		"service":        func(r *run.Result) { r.Service = "other" },
		"target":         func(r *run.Result) { r.Target = "http://other:8080" },
		"target_version": func(r *run.Result) { r.TargetVersion = "v1" },
	} {
		t.Run(name, func(t *testing.T) {
			wantVerdict(t, done(batchv1.JobComplete, 0, result(run.Pass, mutate)).run(t), run.Undecidable, run.JobResult)
		})
	}
}

func TestRunnerExitCodeMismatch(t *testing.T) {
	for name, tc := range map[string]struct {
		code    int32
		verdict run.Verdict
	}{
		"pass_exit_1":    {1, run.Pass},
		"fail_exit_0":    {0, run.Fail},
		"undecided_0":    {0, run.Undecidable},
		"pass_exit_4":    {4, run.Pass},
		"unknown_exit_0": {0, "maybe"},
	} {
		t.Run(name, func(t *testing.T) {
			wantVerdict(t, done(batchv1.JobComplete, tc.code, result(tc.verdict)).run(t), run.Undecidable, run.JobResult)
		})
	}
}

func TestRunnerPodProblems(t *testing.T) {
	waiting := func(reason string) corev1.Pod {
		return corev1.Pod{Status: corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{{
			Name: container, State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: reason}},
		}}}}
	}
	// 조건이 없어도 상한까지 기다리지 않고 끝난다.
	for reason := range stuckReasons {
		t.Run(reason, func(t *testing.T) {
			a := &api{pods: []corev1.Pod{waiting(reason)}}
			wantVerdict(t, a.run(t), run.Undecidable, run.JobPod)
		})
	}
	for name, pods := range map[string][]corev1.Pod{
		"no_pod":         nil,
		"two_pods":       {terminated(0), terminated(0)},
		"not_terminated": {waiting("ContainerCreating")},
	} {
		t.Run(name, func(t *testing.T) {
			a := done(batchv1.JobComplete, 0, result(run.Pass))
			a.pods = pods
			wantVerdict(t, a.run(t), run.Undecidable, run.JobPod)
		})
	}
}

func TestRunnerDeadlineExceeded(t *testing.T) {
	a := &api{condition: batchv1.JobFailed, reason: batchv1.JobReasonDeadlineExceeded}
	wantVerdict(t, a.run(t), run.Undecidable, run.JobTimeout)
}

func TestRunnerQueryErrors(t *testing.T) {
	calls := 0
	a := &api{getStatus: http.StatusInternalServerError, onGet: func() { calls++ }}
	wantVerdict(t, a.run(t), run.Undecidable, run.JobAPI)
	// client-go가 500을 다시 시도하지 않으므로 조회 수가 연속 오류 상한과 같다.
	if calls != maxQueryErrs || len(a.deletes) != 1 {
		t.Errorf("calls = %d, deletes = %d", calls, len(a.deletes))
	}

	b := done(batchv1.JobComplete, 0, result(run.Pass))
	n := 0
	b.getStatus = http.StatusInternalServerError
	b.onGet = func() {
		if n++; n == maxQueryErrs {
			b.getStatus = 0
		}
	}
	wantVerdict(t, b.run(t), run.Pass, "")

	c := done(batchv1.JobComplete, 0, result(run.Pass))
	c.logStatus = http.StatusInternalServerError
	wantVerdict(t, c.run(t), run.Undecidable, run.JobAPI)
}

func existing(t *testing.T, mutate func(*batchv1.Job)) *batchv1.Job {
	t.Helper()
	j, err := Manifest(config())
	if err != nil {
		t.Fatal(err)
	}
	mutate(j)
	return j
}

func TestRunnerAlreadyExists(t *testing.T) {
	t.Run("different", func(t *testing.T) {
		for _, key := range []string{annotationService, annotationVersion, annotationTarget, annotationImage} {
			a := done(batchv1.JobComplete, 0, result(run.Pass))
			a.existing = existing(t, func(j *batchv1.Job) { j.Annotations[key] = "other" })
			wantVerdict(t, a.run(t), run.Undecidable, run.JobCreate)
			if len(a.deletes) != 0 {
				t.Errorf("%s: 다른 확인의 Job을 지움", key)
			}
		}
	})
	t.Run("deleting", func(t *testing.T) {
		a := done(batchv1.JobComplete, 0, result(run.Pass))
		a.existing = existing(t, func(j *batchv1.Job) { j.DeletionTimestamp = &metav1.Time{Time: time.Now()} })
		wantVerdict(t, a.run(t), run.Undecidable, run.JobCreate)
		if len(a.deletes) != 0 {
			t.Error("삭제 중인 Job을 다시 지움")
		}
	})
	t.Run("same_continues", func(t *testing.T) {
		a := done(batchv1.JobComplete, 0, result(run.Pass))
		a.existing = existing(t, func(j *batchv1.Job) { j.Annotations["other"] = "added" })
		wantVerdict(t, a.run(t), run.Pass, "")
		if len(a.created) != 0 || len(a.deletes) != 1 {
			t.Errorf("created = %v, deletes = %d", a.created, len(a.deletes))
		}
	})
}

func fakeClient(verb string, err error) *fake.Clientset {
	client := fake.NewSimpleClientset()
	client.PrependReactor(verb, "jobs", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, err
	})
	return client
}

func TestRunnerCreateError(t *testing.T) {
	client := fakeClient("create", errors.New("quota"))
	wantVerdict(t, runJob(context.Background(), t, client), run.Undecidable, run.JobCreate)
	// 거절이 아닌 오류라 생성 뒤에 Job이 있는지 한 번 조회한다.
	if n := len(client.Actions()); n != 2 {
		t.Errorf("actions = %d", n)
	}
}

func TestRunnerDeletesInBackground(t *testing.T) {
	client := fake.NewSimpleClientset()
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	wantVerdict(t, runJob(ctx, t, client), run.Undecidable, run.Cancelled)
	var policies []metav1.DeletionPropagation
	for _, a := range client.Actions() {
		if d, ok := a.(k8stesting.DeleteAction); ok {
			if p := d.GetDeleteOptions().PropagationPolicy; p != nil {
				policies = append(policies, *p)
			}
		}
	}
	if len(policies) != 1 || policies[0] != metav1.DeletePropagationBackground {
		t.Errorf("policies = %v", policies)
	}
}

func TestRunnerDeletesAfterCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a := &api{onGet: cancel}
	res := runJob(ctx, t, a.client(t))
	wantVerdict(t, res, run.Undecidable, run.Cancelled)
	if len(a.deletes) != 1 || res.CleanupError != "" {
		t.Errorf("deletes = %d, cleanup = %q", len(a.deletes), res.CleanupError)
	}
}

// 생성 요청의 응답 전에 취소돼도 생긴 Job은 지운다.
func TestRunnerDeletesAfterCancelDuringCreate(t *testing.T) {
	for name, tc := range map[string]struct {
		api    *api
		reason run.Reason
	}{
		"created":              {&api{}, run.Cancelled},
		"error_but_job_exists": {&api{createStatus: http.StatusInternalServerError, createApplied: true}, run.JobCreate},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			tc.api.onCreate = cancel
			res := runJob(ctx, t, tc.api.client(t))
			wantVerdict(t, res, run.Undecidable, tc.reason)
			if len(tc.api.deletes) != 1 || res.CleanupError != "" {
				t.Errorf("deletes = %d, cleanup = %q", len(tc.api.deletes), res.CleanupError)
			}
		})
	}
}

func TestRunnerCancelledBeforeCreate(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	a := &api{}
	wantVerdict(t, runJob(ctx, t, a.client(t)), run.Undecidable, run.Cancelled)
	if len(a.created) != 0 {
		t.Errorf("created = %v", a.created)
	}
}

func TestRunnerReportsCleanupError(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	res := runJob(ctx, t, fakeClient("delete", errors.New("forbidden")))
	wantVerdict(t, res, run.Undecidable, run.Cancelled)
	if !strings.Contains(res.CleanupError, "deploy-check/dc-"+testID) || !strings.Contains(res.CleanupError, "forbidden") {
		t.Errorf("cleanup = %q", res.CleanupError)
	}
}

func TestRunnerInputError(t *testing.T) {
	c := config()
	c.Image = "x"
	client := fake.NewSimpleClientset()
	if _, err := (Runner{Client: client}).Run(context.Background(), c); !errors.Is(err, run.ErrInput) || len(client.Actions()) != 0 {
		t.Errorf("err = %v, actions = %v", err, client.Actions())
	}
}

func TestRunnerCreateErrorDeletes(t *testing.T) {
	// 응답은 오류인데 Job이 생겼으면 지운다.
	applied := &api{createStatus: http.StatusInternalServerError, createApplied: true}
	res := applied.run(t)
	wantVerdict(t, res, run.Undecidable, run.JobCreate)
	if len(applied.deletes) != 1 || res.CleanupError != "" {
		t.Errorf("deletes = %d, cleanup = %q", len(applied.deletes), res.CleanupError)
	}

	missing := &api{createStatus: http.StatusInternalServerError}
	res = missing.run(t)
	wantVerdict(t, res, run.Undecidable, run.JobCreate)
	if len(missing.deletes) != 0 || res.CleanupError != "" {
		t.Errorf("deletes = %d, cleanup = %q", len(missing.deletes), res.CleanupError)
	}

	unknown := &api{createStatus: http.StatusInternalServerError, createApplied: true, getStatus: http.StatusInternalServerError}
	res = unknown.run(t)
	wantVerdict(t, res, run.Undecidable, run.JobCreate)
	if len(unknown.deletes) != 0 || res.CleanupError == "" {
		t.Errorf("deletes = %d, cleanup = %q", len(unknown.deletes), res.CleanupError)
	}
}

// 생성이 실패한 이름의 Job이 다른 확인의 것이면 지우지 않는다.
func TestRunnerCreateErrorKeepsOtherJob(t *testing.T) {
	a := &api{createStatus: http.StatusInternalServerError}
	other := existing(t, func(j *batchv1.Job) { j.Annotations[annotationVersion] = "other" })
	a.onGet = func() { a.existing = other }
	wantVerdict(t, a.run(t), run.Undecidable, run.JobCreate)
	if len(a.deletes) != 0 {
		t.Error("다른 확인의 Job을 지움")
	}
}

func TestRunnerRejectsUncheckedPass(t *testing.T) {
	log := result(run.Pass, func(r *run.Result) { r.VersionChecked = false })
	a := done(batchv1.JobComplete, 0, log)
	wantVerdict(t, a.run(t), run.Undecidable, run.JobResult)
	if len(a.deletes) != 1 {
		t.Errorf("deletes = %d", len(a.deletes))
	}
}

// 4xx 거절은 Job이 생기지 않아 조회하지 않는다.
func TestRunnerCreateRejected(t *testing.T) {
	resource := schema.GroupResource{Group: "batch", Resource: "jobs"}
	for name, tc := range map[string]struct {
		err     error
		actions int
	}{
		"forbidden":       {apierrors.NewForbidden(resource, "x", errors.New("denied")), 1},
		"bad_request":     {apierrors.NewBadRequest("bad"), 1},
		"request_timeout": {apierrors.NewGenericServerResponse(http.StatusRequestTimeout, "create", resource, "x", "", 0, false), 2},
		"server_timeout":  {apierrors.NewTimeoutError("slow", 0), 2},
	} {
		t.Run(name, func(t *testing.T) {
			client := fakeClient("create", tc.err)
			res := runJob(context.Background(), t, client)
			wantVerdict(t, res, run.Undecidable, run.JobCreate)
			if n := len(client.Actions()); n != tc.actions || res.CleanupError != "" {
				t.Errorf("actions = %d, cleanup = %q", n, res.CleanupError)
			}
		})
	}
}

const forged = "::error::forged"

func TestRunnerRejectsUnknownFileVerdict(t *testing.T) {
	good := run.FileResult{Name: "a.hurl", Verdict: run.Pass, Requests: 1, DeclaredRequests: 1, Asserts: 1}
	for name, verdict := range map[string]run.Verdict{
		"arbitrary": forged, "empty": "", "upper_case": "PASS", "trailing_space": "pass ",
	} {
		t.Run(name, func(t *testing.T) {
			// 정상인 파일 뒤의 파일도 검사한다.
			bad := good
			bad.Name, bad.Verdict = "b.hurl", verdict
			checkRejected(t, func(r *run.Result) { r.Files = []run.FileResult{good, bad} })
		})
	}
}

func TestRunnerRejectsUnknownReason(t *testing.T) {
	for name, mutate := range map[string]func(*run.Result){
		"overall": func(r *run.Result) { r.Reason = forged },
		"file": func(r *run.Result) {
			r.Files = []run.FileResult{{Name: "a.hurl", Verdict: run.Undecidable, Reason: forged}}
		},
	} {
		t.Run(name, func(t *testing.T) { checkRejected(t, mutate) })
	}
}

// checkRejected는 전체 판정과 종료 코드가 맞아도 mutate가 넣은 값 때문에 결과를 버리는지 본다.
func checkRejected(t *testing.T, mutate func(*run.Result)) {
	t.Helper()
	for verdict, code := range map[run.Verdict]int32{run.Pass: 0, run.Fail: 1, run.Undecidable: 3} {
		a := done(batchv1.JobComplete, code, result(verdict, mutate))
		res := a.run(t)
		wantVerdict(t, res, run.Undecidable, run.JobResult)
		if len(res.Files) != 0 || strings.Contains(res.Detail, "forged") || len(a.deletes) != 1 {
			t.Errorf("%s: files = %+v, detail = %q, deletes = %d", verdict, res.Files, res.Detail, len(a.deletes))
		}
	}
}

func TestRunnerKeepsKnownFileValues(t *testing.T) {
	files := []run.FileResult{{Name: "pass.hurl", Verdict: run.Pass}, {Name: "fail.hurl", Verdict: run.Fail}}
	for _, reason := range run.Reasons() {
		files = append(files, run.FileResult{Name: string(reason) + ".hurl", Verdict: run.Undecidable, Reason: reason})
	}
	res := done(batchv1.JobFailed, 1, result(run.Fail, func(r *run.Result) { r.Files = files })).run(t)
	wantVerdict(t, res, run.Fail, "")
	if !reflect.DeepEqual(res.Files, files) {
		t.Errorf("files = %+v, want %+v", res.Files, files)
	}
}
