package job

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"

	"github.com/bot-loop/deploy-check/run"
)

// ResultPrefix는 Job의 로그에서 결과를 싣는 줄의 머리다.
const ResultPrefix = "deploycheck-result: "

const (
	defaultPoll    = 2 * time.Second
	requestTimeout = 10 * time.Second
	deleteTimeout  = 30 * time.Second
	// deadlineGrace는 activeDeadlineSeconds가 지난 뒤 조건이 붙기를 더 기다리는 시간이다.
	deadlineGrace = 60 * time.Second
	maxQueryErrs  = 5
	maxLog        = 2 << 20
)

// 기다려도 시작하지 못하는 대기 이유.
var stuckReasons = map[string]bool{
	"ImagePullBackOff":           true,
	"ErrImageNeverPull":          true,
	"InvalidImageName":           true,
	"CreateContainerConfigError": true,
}

// exitCodes는 허용하는 판정과 그 판정으로 끝난 컨테이너의 종료 코드다.
var exitCodes = map[run.Verdict]int32{run.Pass: 0, run.Fail: 1, run.Undecidable: 3}

// Runner는 확인 Job을 만들고 결과를 모은다.
type Runner struct {
	Client kubernetes.Interface
	Poll   time.Duration // 0이면 2초
}

type failure struct {
	reason run.Reason
	detail string
}

// Run은 run.ErrInput으로 감싼 오류만 돌려준다. 클러스터 오류는 Result의 판정 불가로 나온다.
// 만들었거나 이어받은 Job은 결과와 관계없이 지운다. 생성이 오류로 끝나도 이 확인의 Job이 생겼으면 지운다.
func (r Runner) Run(ctx context.Context, c Config) (run.Result, error) {
	// check는 대상 주소를 결과와 대조할 모양으로 바꾼다.
	if err := c.check(); err != nil {
		return run.Result{}, err
	}
	manifest, err := Manifest(c)
	if err != nil {
		return run.Result{}, err
	}
	res := run.Result{
		SchemaVersion: 1,
		RunID:         c.RunID,
		Service:       c.Service,
		Target:        c.Target,
		TargetVersion: c.TargetVersion,
		StartedAt:     time.Now().UTC(),
		Files:         []run.FileResult{},
	}
	finish := func(f *failure) run.Result {
		res.Verdict, res.Reason, res.Detail = run.Undecidable, f.reason, f.detail
		res.FinishedAt = time.Now().UTC()
		return res
	}
	if ctx.Err() != nil {
		return finish(&failure{reason: run.Cancelled}), nil
	}
	cleanup := func(remove func(context.Context, *batchv1.Job) error) {
		if err := remove(ctx, manifest); err != nil {
			res.CleanupError = fmt.Sprintf("job %s/%s 삭제 실패: %v", manifest.Namespace, manifest.Name, err)
		}
	}
	if f, unknown := r.create(ctx, manifest); f != nil {
		res = finish(f)
		if unknown {
			cleanup(r.deleteCreated)
		}
		return res, nil
	}
	got, f := r.collect(ctx, c, manifest)
	if f == nil {
		res = got
	} else {
		res = finish(f)
	}
	cleanup(r.delete)
	return res, nil
}

// create는 Job을 만든다. 같은 확인의 Job이 이미 있으면 그것을 이어받는다.
// unknown은 생성 요청이 거절이 아닌 오류로 끝나 Job이 생겼는지 모른다는 뜻이다.
func (r Runner) create(ctx context.Context, j *batchv1.Job) (_ *failure, unknown bool) {
	// 요청 도중의 취소는 Job이 생겼는지 알 수 없게 만들어 끊지 않는다. 취소는 다음 단계에서 본다.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), requestTimeout)
	defer cancel()
	jobs := r.Client.BatchV1().Jobs(j.Namespace)
	_, err := jobs.Create(ctx, j, metav1.CreateOptions{})
	if err == nil {
		return nil, false
	}
	if !apierrors.IsAlreadyExists(err) {
		return &failure{run.JobCreate, err.Error()}, !rejected(err)
	}
	old, err := jobs.Get(ctx, j.Name, metav1.GetOptions{})
	if err != nil {
		return &failure{run.JobCreate, err.Error()}, false
	}
	switch {
	case !sameCheck(j, old):
		return &failure{run.JobCreate, "같은 이름의 다른 확인 Job이 있음: " + j.Name}, false
	case old.DeletionTimestamp != nil:
		return &failure{run.JobCreate, "같은 이름의 Job이 삭제 중임: " + j.Name}, false
	}
	return nil, false
}

// rejected는 API 서버가 요청을 4xx로 거절해 객체가 생기지 않은 것이다. 408은 처리 여부를 알 수 없다.
func rejected(err error) bool {
	var status apierrors.APIStatus
	if !errors.As(err, &status) {
		return false
	}
	code := status.Status().Code
	return code >= 400 && code < 500 && code != http.StatusRequestTimeout
}

// sameCheck는 old가 j의 annotation을 모두 같은 값으로 갖는지 본다.
func sameCheck(j, old *batchv1.Job) bool {
	for k, v := range j.Annotations {
		if old.Annotations[k] != v {
			return false
		}
	}
	return true
}

// deleteCreated는 생성이 오류로 끝난 뒤에 이 확인의 Job이 있으면 지운다.
func (r Runner) deleteCreated(ctx context.Context, j *batchv1.Job) error {
	getCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), requestTimeout)
	defer cancel()
	old, err := r.Client.BatchV1().Jobs(j.Namespace).Get(getCtx, j.Name, metav1.GetOptions{})
	switch {
	case apierrors.IsNotFound(err):
		return nil
	case err != nil:
		return err
	case !sameCheck(j, old):
		return nil
	}
	return r.delete(ctx, j)
}

// state는 Job과 그 Pod을 한 번 조회한 결과다.
type state struct {
	job  *batchv1.Job
	pods []corev1.Pod
}

func (r Runner) query(ctx context.Context, j *batchv1.Job) (state, error) {
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	got, err := r.Client.BatchV1().Jobs(j.Namespace).Get(ctx, j.Name, metav1.GetOptions{})
	if err != nil {
		return state{}, err
	}
	pods, err := r.Client.CoreV1().Pods(j.Namespace).List(ctx,
		metav1.ListOptions{LabelSelector: batchv1.JobNameLabel + "=" + j.Name})
	if err != nil {
		return state{}, err
	}
	return state{got, pods.Items}, nil
}

// ended는 Job에 붙은 끝 조건을 돌려준다.
func ended(j *batchv1.Job) (batchv1.JobCondition, bool) {
	for _, c := range j.Status.Conditions {
		if (c.Type == batchv1.JobComplete || c.Type == batchv1.JobFailed) && c.Status == corev1.ConditionTrue {
			return c, true
		}
	}
	return batchv1.JobCondition{}, false
}

func stuck(pods []corev1.Pod) *failure {
	for _, p := range pods {
		for _, s := range p.Status.ContainerStatuses {
			if w := s.State.Waiting; w != nil && stuckReasons[w.Reason] {
				return &failure{run.JobPod, w.Reason + ": " + w.Message}
			}
		}
	}
	return nil
}

// wait는 Job이 끝날 때까지 기다린다.
func (r Runner) wait(ctx context.Context, j *batchv1.Job) (state, *failure) {
	poll := r.Poll
	if poll <= 0 {
		poll = defaultPoll
	}
	limit := time.Duration(*j.Spec.ActiveDeadlineSeconds)*time.Second + deadlineGrace
	start, errs := time.Now(), 0
	for {
		s, err := r.query(ctx, j)
		if ctx.Err() != nil {
			return state{}, &failure{reason: run.Cancelled}
		}
		if err != nil {
			if errs++; errs >= maxQueryErrs {
				return state{}, &failure{run.JobAPI, err.Error()}
			}
		} else {
			errs = 0
			if f := stuck(s.pods); f != nil {
				return state{}, f
			}
			if c, ok := ended(s.job); ok {
				if c.Type == batchv1.JobFailed && c.Reason == batchv1.JobReasonDeadlineExceeded {
					return state{}, &failure{run.JobTimeout, c.Message}
				}
				return s, nil
			}
		}
		if time.Since(start) > limit {
			return state{}, &failure{run.JobTimeout, "Job이 상한 안에 끝나지 않음"}
		}
		select {
		case <-ctx.Done():
			return state{}, &failure{reason: run.Cancelled}
		case <-time.After(poll):
		}
	}
}

// collect는 Job이 끝나기를 기다려 Pod의 결과 줄을 읽고 요청·종료 코드·허용 값과 대조한다.
func (r Runner) collect(ctx context.Context, c Config, j *batchv1.Job) (run.Result, *failure) {
	s, f := r.wait(ctx, j)
	if f != nil {
		return run.Result{}, f
	}
	if len(s.pods) != 1 {
		return run.Result{}, &failure{run.JobPod, fmt.Sprintf("Pod %d개", len(s.pods))}
	}
	var terminated *corev1.ContainerStateTerminated
	for _, cs := range s.pods[0].Status.ContainerStatuses {
		if cs.Name == container {
			terminated = cs.State.Terminated
		}
	}
	if terminated == nil {
		return run.Result{}, &failure{run.JobPod, "컨테이너 종료 상태 없음: " + s.pods[0].Status.Reason}
	}
	log, f := r.log(ctx, j.Namespace, s.pods[0].Name)
	if f != nil {
		return run.Result{}, f
	}
	res, err := parseLog(log)
	if err != nil {
		return run.Result{}, &failure{run.JobResult, err.Error()}
	}
	if res.RunID != c.RunID || res.Service != c.Service || res.Target != c.Target || res.TargetVersion != c.TargetVersion {
		return run.Result{}, &failure{run.JobResult, "결과가 요청한 실행의 것이 아님"}
	}
	// Job은 늘 버전 확인 인자를 주므로 확인 없는 통과는 이 Job이 낸 결과가 아니다.
	if res.Verdict == run.Pass && !res.VersionChecked {
		return run.Result{}, &failure{run.JobResult, "통과 결과에 버전 확인이 없음"}
	}
	if code, ok := exitCodes[res.Verdict]; !ok || code != terminated.ExitCode {
		return run.Result{}, &failure{run.JobResult,
			fmt.Sprintf("종료 코드 %d와 판정 %q가 어긋남", terminated.ExitCode, res.Verdict)}
	}
	if err := checkValues(res); err != nil {
		return run.Result{}, &failure{run.JobResult, err.Error()}
	}
	return res, nil
}

// checkValues는 파일별 판정과 모든 이유가 정해진 값인지 본다. 오류는 result.json에 남으므로 로그의 값을 싣지 않는다.
func checkValues(res run.Result) error {
	reasons := append(run.Reasons(), "")
	if !slices.Contains(reasons, res.Reason) {
		return errors.New("전체 이유가 정해진 값이 아님")
	}
	for i, f := range res.Files {
		if _, ok := exitCodes[f.Verdict]; !ok {
			return fmt.Errorf("%d번째 파일의 판정이 정해진 값이 아님", i+1)
		}
		if !slices.Contains(reasons, f.Reason) {
			return fmt.Errorf("%d번째 파일의 이유가 정해진 값이 아님", i+1)
		}
	}
	return nil
}

// log는 Pod 로그를 상한보다 1바이트 더 읽어 돌려준다.
func (r Runner) log(ctx context.Context, namespace, pod string) ([]byte, *failure) {
	read := func() (data []byte, err error) {
		ctx, cancel := context.WithTimeout(ctx, requestTimeout)
		defer cancel()
		stream, err := r.Client.CoreV1().Pods(namespace).GetLogs(pod, &corev1.PodLogOptions{Container: container}).Stream(ctx)
		if err != nil {
			return nil, err
		}
		defer func() { err = errors.Join(err, stream.Close()) }()
		return io.ReadAll(io.LimitReader(stream, maxLog+1))
	}
	var data []byte
	var err error
	for range maxQueryErrs {
		data, err = read()
		if ctx.Err() != nil {
			return nil, &failure{reason: run.Cancelled}
		}
		if err == nil {
			return data, nil
		}
	}
	return nil, &failure{run.JobAPI, err.Error()}
}

// parseLog는 결과 줄이 정확히 하나일 때만 해석한다.
func parseLog(log []byte) (run.Result, error) {
	var res run.Result
	if len(log) > maxLog {
		return res, errors.New("로그가 상한을 넘음")
	}
	var lines []string
	for line := range strings.SplitSeq(string(log), "\n") {
		if rest, ok := strings.CutPrefix(line, ResultPrefix); ok {
			lines = append(lines, rest)
		}
	}
	if len(lines) != 1 {
		return res, fmt.Errorf("결과 줄 %d개", len(lines))
	}
	if err := json.Unmarshal([]byte(lines[0]), &res); err != nil {
		return run.Result{}, fmt.Errorf("결과 해석: %w", err)
	}
	return res, nil
}

// delete는 Job과 Pod을 지운다. 호출한 쪽이 취소해도 지운다.
func (r Runner) delete(ctx context.Context, j *batchv1.Job) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), deleteTimeout)
	defer cancel()
	// Job API의 기본 정책은 Pod을 남긴다.
	policy := metav1.DeletePropagationBackground
	err := r.Client.BatchV1().Jobs(j.Namespace).Delete(ctx, j.Name, metav1.DeleteOptions{PropagationPolicy: &policy})
	if apierrors.IsNotFound(err) {
		return nil
	}
	return err
}
