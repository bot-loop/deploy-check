//go:build hurl && integration

package isolate

import (
	"context"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/bot-loop/deploy-check/internal/pgtest"
	"github.com/bot-loop/deploy-check/run"
	"github.com/bot-loop/deploy-check/rundb"
	"github.com/bot-loop/deploy-check/runid"
)

const rounds = 20

// TestHurlIsolation은 같은 기대값 세트를 두 개씩 동시에 실행해 docs/measurements/db-isolation.md의 수치를 낸다.
func TestHurlIsolation(t *testing.T) {
	ctx := context.Background()
	demo := filepath.Join(t.TempDir(), "demo")
	if out, err := exec.CommandContext(ctx, "go", "build", "-o", demo, "../cmd/demo").CombinedOutput(); err != nil {
		t.Fatalf("build demo: %v\n%s", err, out)
	}
	server, err := pgtest.Start(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := server.Close(); err != nil {
			t.Error(err)
		}
	})
	config := Config{
		Run:      run.Config{Suite: "testdata/suite/demo", HurlPath: "hurl", Timeout: time.Minute},
		AdminURL: server.AdminURL, RunURL: server.RunURL, Template: pgtest.Template,
		Program: demo, Args: []string{"--addr", "127.0.0.1:0", "--version", "v1"},
	}
	// pair는 실행 두 개를 동시에 돌리고 실패한 건수를 센다.
	pair := func(execute func(context.Context, Config) (run.Result, error)) int {
		var results [2]run.Result
		var errs [2]error
		var wg sync.WaitGroup
		for i := range results {
			wg.Go(func() { results[i], errs[i] = execute(ctx, config) })
		}
		wg.Wait()
		failed := 0
		for i, res := range results {
			// 판정 불가는 거짓 실패의 증거가 아니라 측정 실패다.
			if errs[i] != nil || res.Verdict == run.Undecidable || res.CleanupError != "" {
				t.Fatalf("run: %v, %+v", errs[i], res)
			}
			if res.Verdict == run.Fail {
				failed++
			}
		}
		return failed
	}

	isolatedFailures := 0
	for range rounds {
		isolatedFailures += pair(Run)
	}

	admin, err := rundb.Open(ctx, server.AdminURL)
	if err != nil {
		t.Fatal(err)
	}
	sharedPairs := 0
	for range rounds {
		id, err := runid.New()
		if err != nil {
			t.Fatal(err)
		}
		name, err := admin.Create(ctx, pgtest.Template, id)
		if err != nil {
			t.Fatal(err)
		}
		// 같은 코드에서 DB 생성과 삭제만 바꿔 두 실행이 DB 하나를 쓰게 한다.
		shared := runner{
			create:    func(context.Context, runid.ID) (rundb.Name, error) { return name, nil },
			drop:      func(context.Context, rundb.Name) error { return nil },
			startWait: startWait,
			stopGrace: stopGrace,
		}
		if pair(shared.run) > 0 {
			sharedPairs++
		}
		if err := admin.Drop(ctx, name); err != nil {
			t.Fatal(err)
		}
	}
	if err := admin.Close(ctx); err != nil {
		t.Fatal(err)
	}

	conn, err := pgx.Connect(ctx, server.SuperURL)
	if err != nil {
		t.Fatal(err)
	}
	var postgres string
	if err := conn.QueryRow(ctx, "SHOW server_version").Scan(&postgres); err != nil {
		t.Fatal(err)
	}
	if err := conn.Close(ctx); err != nil {
		t.Fatal(err)
	}
	hurl, err := exec.CommandContext(ctx, "hurl", "--version").Output()
	if err != nil {
		t.Fatal(err)
	}
	version, _, _ := strings.Cut(string(hurl), "\n")
	t.Logf("isolated: %d failed of %d runs", isolatedFailures, 2*rounds)
	t.Logf("shared: %d of %d pairs had a failure", sharedPairs, rounds)
	t.Logf("go %s, %s/%s, postgres %s, %s, at %s",
		runtime.Version(), runtime.GOOS, runtime.GOARCH, postgres, version, time.Now().UTC().Format(time.RFC3339))
	if isolatedFailures != 0 {
		t.Errorf("isolated runs failed %d times", isolatedFailures)
	}
	if sharedPairs == 0 {
		t.Error("shared database produced no failure, the measurement proves nothing")
	}
}
