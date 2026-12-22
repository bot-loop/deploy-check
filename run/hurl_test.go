//go:build hurl

package run

import (
	"net/http/httptest"
	"testing"
	"time"

	"github.com/bot-loop/deploy-check/demo"
)

// runSuite는 PATH의 Hurl로 testdata/suite/<name>을 target에 실행한다.
func runSuite(t *testing.T, name, target string) Result {
	t.Helper()
	return runOK(t, Config{Suite: "testdata/suite/" + name, Target: target, HurlPath: "hurl", Timeout: time.Minute})
}

func demoURL(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(demo.New("test", demo.Mutation{}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func TestHurlSmokePass(t *testing.T) {
	res := runSuite(t, "pass", demoURL(t))
	wantJudged(t, res, Pass, "")
	if f := res.Files[0]; f.Requests != 2 || f.Asserts == 0 {
		t.Fatalf("file = %+v", f)
	}
}

func TestHurlSmokeFail(t *testing.T) {
	res := runSuite(t, "fail", demoURL(t))
	wantJudged(t, res, Fail, "")
	failures := res.Files[0].Failures
	if len(failures) != 1 || failures[0].Request != 3 || failures[0].Line != 9 {
		t.Fatalf("failures = %+v", failures)
	}
}

func TestHurlConnectionRefused(t *testing.T) {
	srv := httptest.NewServer(demo.New("test", demo.Mutation{}))
	url := srv.URL
	srv.Close()
	wantJudged(t, runSuite(t, "pass", url), Undecidable, RuntimeError)
}

func TestHurlIgnoresNoAssertEnv(t *testing.T) {
	t.Setenv("HURL_NO_ASSERT", "true")
	wantJudged(t, runSuite(t, "fail", demoURL(t)), Fail, "")
}
