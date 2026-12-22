package mutate

import (
	"context"
	"errors"
	"io"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/bot-loop/deploy-check/demo"
	"github.com/bot-loop/deploy-check/run"
)

var errRunner = errors.New("runner")

func failed() run.Result {
	return run.Result{Verdict: run.Fail, Files: []run.FileResult{
		{Name: "a.hurl", Verdict: run.Pass},
		{Name: "b.hurl", Verdict: run.Fail, Failures: []run.Failure{{Request: 1, Line: 7}, {Request: 2, Line: 9}}},
	}}
}

func passed() run.Result {
	return run.Result{Verdict: run.Pass, SuiteDigest: "sha256:abc", HurlVersion: run.HurlVersion}
}

// fake는 1번째와 마지막 실행을 돌연변이 없는 실행으로 보고 나머지를 Mutations 순서로 대응시키는 Runner다.
func fake(before, after run.Result, mutant func(demo.Mutation) run.Result) (Runner, *[]run.Config) {
	ms := demo.Mutations()
	calls := &[]run.Config{}
	return func(_ context.Context, c run.Config) (run.Result, error) {
		*calls = append(*calls, c)
		switch n := len(*calls); {
		case n == 1:
			return before, nil
		case n == len(ms)+2:
			return after, nil
		default:
			return mutant(ms[n-2]), nil
		}
	}, calls
}

func detectAll(demo.Mutation) run.Result { return failed() }

func measure(t *testing.T, r Runner) (Report, error) {
	t.Helper()
	return Measure(context.Background(), "suite-dir", "hurl-path", r)
}

func TestMeasureRunsAllMutations(t *testing.T) {
	r, calls := fake(passed(), passed(), detectAll)
	report, err := measure(t, r)
	if err != nil {
		t.Fatal(err)
	}
	ms := demo.Mutations()
	got := make([]demo.Mutation, len(report.Rows))
	for i, row := range report.Rows {
		got[i] = row.Mutation
		if row.Outcome != Detected || row.Evidence != "b.hurl:7" {
			t.Errorf("row = %+v", row)
		}
	}
	if !slices.Equal(got, ms) || len(*calls) != len(ms)+2 {
		t.Fatalf("rows = %v, calls = %d", got, len(*calls))
	}
	for _, c := range *calls {
		if c.Suite != "suite-dir" || c.HurlPath != "hurl-path" || c.Timeout != 2*time.Minute {
			t.Fatalf("config = %+v", c)
		}
	}
	if report.SuiteDigest != "sha256:abc" || report.HurlVersion != run.HurlVersion || report.StartedAt.IsZero() {
		t.Fatalf("report = %+v", report)
	}
}

// 실행마다 그 돌연변이를 넣은 서버가 127.0.0.1에 떠 있고, 실행이 끝나면 닫힌다.
func TestMeasureServesMutantPerRun(t *testing.T) {
	var targets []string
	var statuses []int
	client := &http.Client{Transport: &http.Transport{DisableKeepAlives: true}}
	get := func(url string) (int, error) {
		resp, err := client.Get(url)
		if err != nil {
			return 0, err
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		return resp.StatusCode, resp.Body.Close()
	}
	_, err := measure(t, func(_ context.Context, c run.Config) (run.Result, error) {
		targets = append(targets, c.Target)
		status, err := get(c.Target + "/healthz")
		if err != nil {
			return run.Result{}, err
		}
		statuses = append(statuses, status)
		return passed(), nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// Mutations의 첫 항목이 status-health이므로 두 번째 실행만 500이다.
	for i, status := range statuses {
		want := http.StatusOK
		if i == 1 {
			want = http.StatusInternalServerError
		}
		if status != want {
			t.Errorf("run %d: status = %d, want %d", i, status, want)
		}
	}
	for _, target := range targets {
		if _, err := get(target + "/healthz"); err == nil {
			t.Errorf("%s: server still open", target)
		}
	}
}

func TestMeasureBaselineFails(t *testing.T) {
	for name, before := range map[string]run.Result{
		"fail":        failed(),
		"undecidable": {Verdict: run.Undecidable, Reason: run.ToolMissing},
	} {
		t.Run(name, func(t *testing.T) {
			r, calls := fake(before, passed(), detectAll)
			if _, err := measure(t, r); !errors.Is(err, ErrBaseline) {
				t.Fatalf("err = %v", err)
			}
			if len(*calls) != 1 {
				t.Fatalf("calls = %d", len(*calls))
			}
		})
	}
}

func TestMeasureBaselineAfterFails(t *testing.T) {
	r, _ := fake(passed(), failed(), detectAll)
	report, err := measure(t, r)
	if !errors.Is(err, ErrBaseline) || report.Rows != nil {
		t.Fatalf("report = %+v, err = %v", report, err)
	}
}

func TestMeasureUndecidableIsNotDetected(t *testing.T) {
	for name, res := range map[string]run.Result{
		"undecidable": {Verdict: run.Undecidable, Reason: run.RuntimeError},
		"no verdict":  {Reason: run.RuntimeError},
	} {
		t.Run(name, func(t *testing.T) {
			r, _ := fake(passed(), passed(), func(m demo.Mutation) run.Result {
				if m.Name == "delay-time" {
					return res
				}
				return failed()
			})
			report, err := measure(t, r)
			if err != nil {
				t.Fatal(err)
			}
			last := report.Rows[len(report.Rows)-1]
			if last.Outcome != Undecidable || last.Evidence != "runtime_error" {
				t.Fatalf("row = %+v", last)
			}
			if missed, decided := report.FalsePass(); missed != 0 || decided != len(report.Rows)-1 {
				t.Fatalf("missed = %d, decided = %d", missed, decided)
			}
		})
	}
}

func TestMeasureMissedMutation(t *testing.T) {
	r, _ := fake(passed(), passed(), func(m demo.Mutation) run.Result {
		if m.Name == "field-items" {
			return passed()
		}
		return failed()
	})
	report, err := measure(t, r)
	if err != nil {
		t.Fatal(err)
	}
	var missedNames []string
	for _, row := range report.Rows {
		if row.Outcome == Missed {
			missedNames = append(missedNames, row.Mutation.Name)
		}
	}
	missed, decided := report.FalsePass()
	if !slices.Equal(missedNames, []string{"field-items"}) || missed != 1 || decided != len(demo.Mutations()) {
		t.Fatalf("missed = %v, %d/%d", missedNames, missed, decided)
	}
}

// 실행 오류는 측정 앞, 중간, 뒤 어디에서 나도 그대로 돌려준다.
func TestMeasureRunnerError(t *testing.T) {
	for name, at := range map[string]int{"before": 1, "mutant": 5, "after": len(demo.Mutations()) + 2} {
		t.Run(name, func(t *testing.T) {
			n := 0
			_, err := measure(t, func(context.Context, run.Config) (run.Result, error) {
				if n++; n == at {
					return run.Result{}, errRunner
				}
				return passed(), nil
			})
			if !errors.Is(err, errRunner) || errors.Is(err, ErrBaseline) || n != at {
				t.Fatalf("err = %v, calls = %d", err, n)
			}
		})
	}
}
