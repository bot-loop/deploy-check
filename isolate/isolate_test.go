package isolate

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/bot-loop/deploy-check/internal/neutral/neutraltest"
	"github.com/bot-loop/deploy-check/run"
	"github.com/bot-loop/deploy-check/rundb"
	"github.com/bot-loop/deploy-check/runid"
)

// TestMain은 "fake-target <mode>"로 다시 실행되면 대상 프로그램 흉내를 낸다.
func TestMain(m *testing.M) {
	if len(os.Args) > 2 && os.Args[1] == "fake-target" {
		os.Exit(fakeTarget(os.Args[2], os.Args[3:]))
	}
	os.Exit(m.Run())
}

func fakeTarget(mode string, args []string) int {
	term := make(chan os.Signal, 1)
	signal.Notify(term, syscall.SIGTERM)
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return 1
	}
	listening := "listening " + ln.Addr().String()
	switch mode {
	case "env":
		if err := os.WriteFile(args[0], []byte(strings.Join(os.Environ(), "\n")), 0o600); err != nil {
			return 1
		}
	case "undeletable":
		if err := fillUndeletable(filepath.Join(os.Getenv("HOME"), neutraltest.CommandText)); err != nil {
			return 1
		}
	case "exit":
		fmt.Println(listening)
		return 0
	case "no-line":
		return 0
	case "silent":
		<-term
		return 0
	case "other-line":
		listening = "ready " + ln.Addr().String()
	case "non-loopback":
		listening = "listening 10.0.0.1:80"
	case "unspecified":
		listening = "listening 0.0.0.0:80"
	case "port-zero":
		listening = "listening 127.0.0.1:0"
	case "ignore-term":
		if err := os.WriteFile(args[0], []byte(fmt.Sprint(os.Getpid())), 0o600); err != nil {
			return 1
		}
		fmt.Println(listening)
		time.Sleep(time.Minute)
		return 0
	}
	fmt.Println(listening)
	// 첫 줄 뒤의 출력은 pipe 크기를 넘어도 막히지 않아야 한다.
	fmt.Println(strings.Repeat("x", 1<<20))
	if len(args) > 1 {
		if err := os.WriteFile(args[1], nil, 0o600); err != nil {
			return 1
		}
	}
	<-term
	return 0
}

// fillUndeletable은 안의 파일을 지울 수 없는 디렉터리를 만든다.
func fillUndeletable(dir string) error {
	if err := os.Mkdir(dir, 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, "file"), nil, 0o600); err != nil {
		return err
	}
	return os.Chmod(dir, 0o500) //nolint:gosec // 디렉터리는 실행 권한이 있어야 읽힘
}

const passReport = `[{"filename":"./smoke.hurl","success":true,"entries":[{"index":1,"asserts":[{"success":true,"line":2}]},{"index":2,"asserts":[{"success":true,"line":5}]}]}]`

// fakeHurl은 before를 실행한 뒤 통과 보고를 쓴다.
func fakeHurl(t *testing.T, before string) string {
	t.Helper()
	script := `#!/bin/sh
if [ "$1" = --version ]; then
	echo "hurl 8.1.0 (fake)"
	exit 0
fi
while [ $# -gt 0 ]; do
	if [ "$1" = --report-json ]; then report=$2; fi
	shift
done
` + before + `
mkdir -p "$report"
cat > "$report/report.json" <<'REPORT'
` + passReport + `
REPORT
`
	path := filepath.Join(t.TempDir(), "hurl")
	if err := os.WriteFile(path, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	return path
}

const (
	testName = rundb.Name("dcrun_20261222093000_0123456789abcdef")
	adminURL = "postgres://dc_admin:secret@127.0.0.1:1/postgres"
	runURL   = "postgres://dc_run@127.0.0.1:1/postgres?sslmode=disable"
)

type database struct {
	created, dropped []rundb.Name
	createErr        error
	dropErr          error
	dropCtxErr       error
}

func (d *database) runner() runner {
	return runner{
		create: func(context.Context, runid.ID) (rundb.Name, error) {
			if d.createErr != nil {
				return "", d.createErr
			}
			d.created = append(d.created, testName)
			return testName, nil
		},
		drop: func(ctx context.Context, n rundb.Name) error {
			d.dropped, d.dropCtxErr = append(d.dropped, n), ctx.Err()
			return d.dropErr
		},
		startWait: 10 * time.Second,
		stopGrace: 10 * time.Second,
	}
}

func config(hurl, mode string, args ...string) Config {
	return Config{
		Run:      run.Config{Suite: "../run/testdata/suite/pass", HurlPath: hurl, Timeout: time.Minute},
		AdminURL: adminURL,
		RunURL:   runURL,
		Template: "demo_template",
		Program:  os.Args[0],
		Args:     append([]string{"fake-target", mode}, args...),
	}
}

func execute(t *testing.T, d *database, c Config) run.Result {
	t.Helper()
	res, err := d.runner().run(context.Background(), c)
	if err != nil {
		t.Fatal(err)
	}
	if res.RunID == "" || res.SuiteDigest == "" || res.Service != "pass" || res.StartedAt.IsZero() || res.FinishedAt.Before(res.StartedAt) {
		t.Errorf("result = %+v", res)
	}
	return res
}

func assertDropped(t *testing.T, d *database) {
	t.Helper()
	if !slices.Equal(d.dropped, []rundb.Name{testName}) || d.dropCtxErr != nil {
		t.Errorf("dropped = %v, context error %v", d.dropped, d.dropCtxErr)
	}
}

func TestIsolatePass(t *testing.T) {
	d := &database{}
	drained := filepath.Join(t.TempDir(), "drained")
	res := execute(t, d, config(fakeHurl(t, "while [ ! -e '"+drained+"' ]; do sleep 0.05; done"), "serve", "", drained))
	if res.Verdict != run.Pass || res.CleanupError != "" || !strings.HasPrefix(res.Target, "http://127.0.0.1:") {
		t.Errorf("result = %+v", res)
	}
	assertDropped(t, d)
}

func TestIsolateChildEnvironment(t *testing.T) {
	t.Setenv("DEPLOYCHECK_DB_ADMIN_URL", adminURL)
	file := filepath.Join(t.TempDir(), "env")
	d := &database{}
	if res := execute(t, d, config(fakeHurl(t, ""), "env", file)); res.Verdict != run.Pass {
		t.Fatalf("result = %+v", res)
	}
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	env := map[string]string{}
	for _, line := range strings.Split(string(data), "\n") {
		k, v, _ := strings.Cut(line, "=")
		env[k] = v
	}
	var keys []string
	for k := range env {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	if !slices.Equal(keys, []string{"DATABASE_URL", "HOME", "PATH", "TMPDIR"}) {
		t.Errorf("keys = %v", keys)
	}
	if want := "postgres://dc_run@127.0.0.1:1/" + string(testName) + "?sslmode=disable"; env["DATABASE_URL"] != want {
		t.Errorf("DATABASE_URL = %q, want %q", env["DATABASE_URL"], want)
	}
	if _, err := os.Stat(env["HOME"]); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("HOME %q remains: %v", env["HOME"], err)
	}
}

func TestIsolateCreateFailure(t *testing.T) {
	ran := filepath.Join(t.TempDir(), "ran")
	d := &database{createErr: &rundb.Error{Op: "DB 생성 실패", Err: errors.New("host=db.example")}}
	res := execute(t, d, config(fakeHurl(t, ""), "env", ran))
	if res.Verdict != run.Undecidable || res.Reason != run.DBCreate || res.Detail != "DB 생성 실패" || len(d.dropped) != 0 {
		t.Errorf("result = %+v, dropped %v", res, d.dropped)
	}
	if _, err := os.Stat(ran); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("program started: %v", err)
	}
}

func TestIsolateTargetStart(t *testing.T) {
	for name, mode := range map[string]string{
		"no line": "no-line", "silent": "silent", "other line": "other-line",
	} {
		t.Run(name, func(t *testing.T) { assertTargetStart(t, config("", mode)) })
	}
	t.Run("missing program", func(t *testing.T) {
		c := config("", "serve")
		c.Program = filepath.Join(t.TempDir(), "none")
		assertTargetStart(t, c)
	})
}

func TestIsolateRejectsNonLoopbackAddress(t *testing.T) {
	for _, mode := range []string{"non-loopback", "unspecified", "port-zero"} {
		t.Run(mode, func(t *testing.T) { assertTargetStart(t, config("", mode)) })
	}
}

// assertTargetStart는 Hurl을 실행하지 않고 target_start로 끝나는지 본다.
func assertTargetStart(t *testing.T, c Config) {
	t.Helper()
	ran := filepath.Join(t.TempDir(), "ran")
	c.Run.HurlPath = fakeHurl(t, "touch '"+ran+"'")
	d := &database{}
	r := d.runner()
	r.startWait = 2 * time.Second
	res, err := r.run(context.Background(), c)
	if err != nil {
		t.Fatal(err)
	}
	if res.Verdict != run.Undecidable || res.Reason != run.TargetStart {
		t.Errorf("result = %+v", res)
	}
	if _, err := os.Stat(ran); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("hurl ran: %v", err)
	}
	assertDropped(t, d)
}

func TestIsolateTargetExit(t *testing.T) {
	d := &database{}
	res := execute(t, d, config(fakeHurl(t, "sleep 1"), "exit"))
	if res.Verdict != run.Undecidable || res.Reason != run.TargetExit {
		t.Errorf("result = %+v", res)
	}
	assertDropped(t, d)
}

func TestIsolateKillsTargetIgnoringSignal(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "pid")
	d := &database{}
	r := d.runner()
	r.stopGrace = 200 * time.Millisecond
	begin := time.Now()
	res, err := r.run(context.Background(), config(fakeHurl(t, ""), "ignore-term", pidFile))
	if err != nil || res.Verdict != run.Pass {
		t.Fatalf("result = %+v, %v", res, err)
	}
	if elapsed := time.Since(begin); elapsed > 30*time.Second {
		t.Errorf("elapsed = %v", elapsed)
	}
	data, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatal(err)
	}
	var pid int
	if _, err := fmt.Sscan(string(data), &pid); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Kill(pid, 0); !errors.Is(err, syscall.ESRCH) {
		t.Errorf("target %d still runs: %v", pid, err)
	}
}

// 대상 프로그램이 HOME에 만든 이름은 임시 폴더를 지우지 못한 오류에 그대로 들어간다.
func TestIsolateNeutralizesCleanupLog(t *testing.T) {
	tmp := t.TempDir()
	hurl := fakeHurl(t, "")
	t.Setenv("TMPDIR", tmp)
	t.Cleanup(func() {
		dirs, err := filepath.Glob(filepath.Join(tmp, "deploycheck-home-*", "x *"))
		if err != nil || len(dirs) != 1 {
			t.Errorf("남은 폴더 = %q, err = %v", dirs, err)
		}
		for _, dir := range dirs {
			_ = os.Chmod(dir, 0o700) //nolint:gosec // 임시 디렉터리를 지울 수 있게 되돌림
		}
	})
	out := neutraltest.CaptureLog(t)
	if res := execute(t, &database{}, config(hurl, "undeletable")); res.Verdict != run.Pass {
		t.Errorf("result = %+v", res)
	}
	if !strings.Contains(out.String(), "clean up target: ") {
		t.Errorf("log = %q", out)
	}
	neutraltest.Check(t, out.String())
}

func TestIsolateDropsAfterCancel(t *testing.T) {
	started := filepath.Join(t.TempDir(), "started")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		for ctx.Err() == nil {
			if _, err := os.Stat(started); err == nil {
				cancel()
			}
			time.Sleep(10 * time.Millisecond)
		}
	}()
	d := &database{}
	res, err := d.runner().run(ctx, config(fakeHurl(t, "touch '"+started+"'\nexec sleep 30"), "serve"))
	if err != nil {
		t.Fatal(err)
	}
	if res.Verdict != run.Undecidable || res.Reason != run.Cancelled {
		t.Errorf("result = %+v", res)
	}
	assertDropped(t, d)
}

func TestIsolateReportsDropFailure(t *testing.T) {
	d := &database{dropErr: errors.New("busy")}
	res := execute(t, d, config(fakeHurl(t, ""), "serve"))
	if res.Verdict != run.Pass || res.Reason != "" {
		t.Errorf("verdict = %s (%s), want pass", res.Verdict, res.Reason)
	}
	if !strings.Contains(res.CleanupError, string(testName)) || !strings.Contains(res.CleanupError, "busy") {
		t.Errorf("cleanup_error = %q", res.CleanupError)
	}
}

func TestIsolateRejectsSameRole(t *testing.T) {
	c := config("", "serve")
	c.RunURL = "postgres://dc_admin@db.example/postgres"
	assertRejected(t, c)
}

func TestIsolateRejectsInput(t *testing.T) {
	for name, change := range map[string]func(*Config){
		"no admin url":   func(c *Config) { c.AdminURL = "" },
		"no run url":     func(c *Config) { c.RunURL = "" },
		"bad admin url":  func(c *Config) { c.AdminURL = "postgres://u:secret@[::1" },
		"run url as dsn": func(c *Config) { c.RunURL = "host=db user=dc_run password=secret" },
		"template":       func(c *Config) { c.Template = "Demo" },
		"no program":     func(c *Config) { c.Program = "" },
		"target":         func(c *Config) { c.Run.Target = "http://127.0.0.1:1" },
		"no timeout":     func(c *Config) { c.Run.Timeout = 0 },
		"long timeout":   func(c *Config) { c.Run.Timeout = MaxTimeout + time.Second },
		"suite":          func(c *Config) { c.Run.Suite = "none" },
	} {
		t.Run(name, func(t *testing.T) {
			c := config("", "serve")
			change(&c)
			assertRejected(t, c)
		})
	}
}

func assertRejected(t *testing.T, c Config) {
	t.Helper()
	d := &database{}
	_, err := d.runner().run(context.Background(), c)
	if !errors.Is(err, run.ErrInput) || strings.Contains(err.Error(), "secret") || len(d.created) != 0 {
		t.Errorf("err = %v, created %v", err, d.created)
	}
}

// 관리 접속에 실패해도 Run은 판정 불가를 돌려주고 접속 정보를 싣지 않는다.
func TestRunAdminUnreachable(t *testing.T) {
	res, err := Run(context.Background(), config("", "serve"))
	if err != nil {
		t.Fatal(err)
	}
	if res.Verdict != run.Undecidable || res.Reason != run.DBCreate || res.Detail != "관리 접속 실패" {
		t.Errorf("result = %+v", res)
	}
}
