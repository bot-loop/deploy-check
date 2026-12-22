package run

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// versions는 요청마다 next가 준 버전으로 응답한다.
func versions(t *testing.T, next func(n int64) string) (string, *atomic.Int64) {
	t.Helper()
	count := new(atomic.Int64)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("X-Version", next(count.Add(1)))
		w.WriteHeader(http.StatusInternalServerError) // 상태 코드는 보지 않는다.
	}))
	t.Cleanup(srv.Close)
	return srv.URL, count
}

func probe(wait time.Duration) *Probe {
	return &Probe{Path: "/healthz", Header: "X-Version", Want: "v2", Wait: wait}
}

// probed는 Hurl이 실행됐는지와 함께 결과를 돌려준다.
func probed(t *testing.T, target string, p *Probe) (Result, bool) {
	t.Helper()
	ran := t.TempDir() + "/ran"
	c := config(fakeHurl(t, HurlVersion, "touch "+ran+"\n"+writeReport(t, "pass")))
	c.Target, c.Probe, c.RunID = target, p, "0123456789abcdef"
	res := runOK(t, c)
	if res.RunID != c.RunID {
		t.Errorf("run id = %q", res.RunID)
	}
	return res, exists(ran)
}

func TestProbeMatches(t *testing.T) {
	target, count := versions(t, func(int64) string { return "v2" })
	res, ran := probed(t, target, probe(30*time.Second))
	wantJudged(t, res, Pass, "")
	if !ran || !res.VersionChecked || count.Load() != 4 {
		t.Errorf("ran = %v, checked = %v, requests = %d", ran, res.VersionChecked, count.Load())
	}
}

func TestProbeOldVersion(t *testing.T) {
	target, _ := versions(t, func(int64) string { return "v1\t" + strings.Repeat("x", 200) })
	res, ran := probed(t, target, probe(1500*time.Millisecond))
	wantJudged(t, res, Undecidable, VersionMismatch)
	if ran || res.VersionChecked {
		t.Errorf("ran = %v, checked = %v", ran, res.VersionChecked)
	}
	if want := "마지막으로 본 버전: v1" + strings.Repeat("x", 126); res.Detail != want {
		t.Errorf("detail = %q", res.Detail)
	}
}

func TestProbeNeedsThreeInARow(t *testing.T) {
	// v2, v2, v1이 되풀이되면 연속 3번이 없다.
	target, _ := versions(t, func(n int64) string {
		if n%3 == 0 {
			return "v1"
		}
		return "v2"
	})
	res, ran := probed(t, target, probe(4500*time.Millisecond))
	wantJudged(t, res, Undecidable, VersionMismatch)
	if ran {
		t.Error("Hurl을 실행함")
	}
}

func TestProbeDoesNotFollowRedirect(t *testing.T) {
	other, _ := versions(t, func(int64) string { return "v2" })
	srv := httptest.NewServer(http.RedirectHandler(other, http.StatusFound))
	defer srv.Close()
	// 따라갔다면 연속 3번을 채울 만큼 기다린다.
	res, ran := probed(t, srv.URL, probe(3500*time.Millisecond))
	wantJudged(t, res, Undecidable, VersionMismatch)
	if ran {
		t.Error("Hurl을 실행함")
	}
}

func TestProbeUnreachable(t *testing.T) {
	res, _ := probed(t, "http://127.0.0.1:1", probe(1500*time.Millisecond))
	wantJudged(t, res, Undecidable, VersionMismatch)
	if !strings.HasPrefix(res.Detail, "버전 요청 실패: ") {
		t.Errorf("detail = %q", res.Detail)
	}
}

func TestProbeCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	c := config(fakeHurl(t, HurlVersion, "exit 0"))
	c.Probe = probe(time.Minute)
	res, err := Run(ctx, c)
	if err != nil {
		t.Fatal(err)
	}
	wantJudged(t, res, Undecidable, Cancelled)
}

func TestRecheckKeepsUndecidableReason(t *testing.T) {
	target, _ := versions(t, func(int64) string { return "v1" })
	res := Result{Verdict: Undecidable, Reason: Timeout}
	recheck(context.Background(), *probe(time.Second), target, &res)
	if res.Reason != Timeout || res.VersionChecked {
		t.Errorf("result = %+v", res)
	}
	res = Result{Verdict: Fail}
	recheck(context.Background(), *probe(time.Second), target, &res)
	wantJudged(t, res, Undecidable, VersionMismatch)
}

func TestProbeCheck(t *testing.T) {
	for name, mutate := range map[string]func(*Probe){
		"path":   func(p *Probe) { p.Path = "healthz" },
		"header": func(p *Probe) { p.Header = "" },
		"want":   func(p *Probe) { p.Want = "" },
		"wait":   func(p *Probe) { p.Wait = 0 },
	} {
		p := probe(time.Second)
		mutate(p)
		c := config("hurl")
		c.Probe = p
		if _, err := Run(context.Background(), c); !errors.Is(err, ErrInput) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}
