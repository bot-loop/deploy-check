// Package mutate는 데모 서비스에 돌연변이를 하나씩 넣고 기대값이 실패하는지 잰다.
package mutate

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"time"

	"github.com/bot-loop/deploy-check/demo"
	"github.com/bot-loop/deploy-check/run"
)

// Runner는 기대값 실행 한 번이다. 실제 측정에서는 run.Run이다.
type Runner func(ctx context.Context, c run.Config) (run.Result, error)

// Outcome은 돌연변이 하나에 대한 결과다.
type Outcome string

const (
	Detected    Outcome = "detected"    // 판정이 실패
	Missed      Outcome = "missed"      // 판정이 통과. 거짓 통과
	Undecidable Outcome = "undecidable" // 판정 불가
)

// Row는 돌연변이 하나의 측정 결과다.
type Row struct {
	Mutation demo.Mutation
	Outcome  Outcome
	Evidence string // 잡은 단언의 "파일:줄". 판정 불가면 이유 코드
}

// Report는 측정 한 번의 결과다.
type Report struct {
	Rows        []Row
	SuiteDigest string
	HurlVersion string
	StartedAt   time.Time
}

// ErrBaseline은 돌연변이 없는 실행이 통과하지 않아 측정이 무효인 경우다.
var ErrBaseline = errors.New("돌연변이 없는 실행이 통과하지 않음")

const (
	runTimeout  = 2 * time.Minute
	demoVersion = "mutate"
)

// Measure는 돌연변이 없는 실행, demo.Mutations의 실행, 돌연변이 없는 실행을 차례로 한다.
// 앞뒤의 돌연변이 없는 실행이 통과가 아니면 ErrBaseline이다.
func Measure(ctx context.Context, suite, hurlPath string, r Runner) (Report, error) {
	c := run.Config{Suite: suite, HurlPath: hurlPath, Timeout: runTimeout}
	report := Report{StartedAt: time.Now().UTC()}

	before, err := baseline(ctx, c, r)
	if err != nil {
		return Report{}, fmt.Errorf("측정 전: %w", err)
	}
	report.SuiteDigest, report.HurlVersion = before.SuiteDigest, before.HurlVersion

	for _, m := range demo.Mutations() {
		res, err := execute(ctx, c, m, r)
		if err != nil {
			return Report{}, fmt.Errorf("%s: %w", m.Name, err)
		}
		report.Rows = append(report.Rows, judge(m, res))
	}

	// 측정 중에 환경이 깨지면 그 뒤의 실패를 돌연변이 탐지로 잘못 센다.
	if _, err := baseline(ctx, c, r); err != nil {
		return Report{}, fmt.Errorf("측정 후: %w", err)
	}
	return report, nil
}

func baseline(ctx context.Context, c run.Config, r Runner) (run.Result, error) {
	res, err := execute(ctx, c, demo.Mutation{}, r)
	if err != nil {
		return run.Result{}, err
	}
	if res.Verdict != run.Pass {
		return run.Result{}, fmt.Errorf("%w: verdict %s, reason %q, 실패 단언 %q",
			ErrBaseline, res.Verdict, res.Reason, firstFailure(res))
	}
	return res, nil
}

// execute는 m을 넣은 데모 서비스를 새로 띄워 한 번 실행하고 닫는다.
func execute(ctx context.Context, c run.Config, m demo.Mutation, r Runner) (res run.Result, err error) {
	l, err := new(net.ListenConfig).Listen(ctx, "tcp", "127.0.0.1:0")
	if err != nil {
		return run.Result{}, err
	}
	srv := &http.Server{Handler: demo.New(demoVersion, m), ReadHeaderTimeout: 5 * time.Second}
	served := make(chan error, 1)
	go func() { served <- srv.Serve(l) }()
	defer func() {
		closeErr := srv.Close()
		serveErr := <-served
		if errors.Is(serveErr, http.ErrServerClosed) {
			serveErr = nil
		}
		err = errors.Join(err, closeErr, serveErr)
	}()
	c.Target = "http://" + l.Addr().String()
	return r(ctx, c)
}

// judge는 실패 판정만 탐지로 센다. 통과와 실패가 아닌 값은 모두 판정 불가다.
func judge(m demo.Mutation, res run.Result) Row {
	switch res.Verdict {
	case run.Fail:
		return Row{Mutation: m, Outcome: Detected, Evidence: firstFailure(res)}
	case run.Pass:
		return Row{Mutation: m, Outcome: Missed}
	default:
		return Row{Mutation: m, Outcome: Undecidable, Evidence: string(res.Reason)}
	}
}

// firstFailure는 첫 실패 단언의 "파일:줄"이다. 없으면 빈 값이다.
func firstFailure(res run.Result) string {
	for _, f := range res.Files {
		if len(f.Failures) > 0 {
			return fmt.Sprintf("%s:%d", f.Name, f.Failures[0].Line)
		}
	}
	return ""
}
