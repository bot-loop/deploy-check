package run

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bot-loop/deploy-check/internal/neutral/neutraltest"
)

// fakeHurl은 버전을 답하고, 실행 때는 $report에 보고 폴더를 담아 body를 실행하는 셸 스크립트다.
func fakeHurl(t *testing.T, version, body string) string {
	t.Helper()
	script := `#!/bin/sh
if [ "$1" = --version ]; then
	echo "hurl ` + version + ` (fake)"
	exit 0
fi
while [ $# -gt 0 ]; do
	if [ "$1" = --report-json ]; then report=$2; fi
	shift
done
` + body + "\n"
	path := filepath.Join(t.TempDir(), "hurl")
	if err := os.WriteFile(path, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	return path
}

func writeReport(t *testing.T, name string) string {
	t.Helper()
	return "mkdir -p \"$report\"\ncat > \"$report/report.json\" <<'REPORT'\n" + string(fixture(t, name)) + "REPORT"
}

func config(hurlPath string) Config {
	return Config{Suite: "testdata/suite/pass", Target: "http://127.0.0.1:1", HurlPath: hurlPath, Timeout: time.Minute}
}

func runOK(t *testing.T, c Config) Result {
	t.Helper()
	res, err := Run(context.Background(), c)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func readLines(t *testing.T, path string) []string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSpace(string(data)), "\n")
}

func TestRunPass(t *testing.T) {
	log := filepath.Join(t.TempDir(), "args")
	body := `printf '%s\n' "$PWD" > ` + log + "\n" + writeReport(t, "pass")
	script := fakeHurl(t, HurlVersion, body)
	c := config(script)
	c.Target = "http://127.0.0.1:1/"
	res := runOK(t, c)
	wantJudged(t, res, Pass, "")
	if res.SchemaVersion != 1 || res.Service != "pass" || res.Target != "http://127.0.0.1:1" ||
		res.HurlVersion != HurlVersion || res.FinishedAt.Before(res.StartedAt) || len(res.Files) != 1 {
		t.Fatalf("result = %+v", res)
	}
	if got := readLines(t, log)[0]; !strings.HasSuffix(got, filepath.FromSlash("testdata/suite/pass")) {
		t.Fatalf("working directory = %s", got)
	}
}

func TestRunArguments(t *testing.T) {
	log := filepath.Join(t.TempDir(), "args")
	path := fakeHurl(t, HurlVersion, "exit 0")
	script, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	recorded := strings.Replace(string(script), "while", `printf '%s\n' "$@" > `+log+"\nwhile", 1)
	if err := os.WriteFile(path, []byte(recorded), 0o700); err != nil {
		t.Fatal(err)
	}
	runOK(t, config(path))
	args := readLines(t, log)
	report := args[slices.Index(args, "--report-json")+1]
	want := []string{
		"--test", "--jobs", "1", "--no-color", "--max-time", "30s", "--report-json", report,
		"--variable", "base_url=http://127.0.0.1:1", "./smoke.hurl",
	}
	if !slices.Equal(args, want) {
		t.Fatalf("args = %q", args)
	}
}

func TestRunToolMissing(t *testing.T) {
	res := runOK(t, config(filepath.Join(t.TempDir(), "no-hurl")))
	wantJudged(t, res, Undecidable, ToolMissing)
	if res.HurlVersion != "" || res.Files == nil {
		t.Fatalf("result = %+v", res)
	}
}

func TestRunToolVersionMismatch(t *testing.T) {
	res := runOK(t, config(fakeHurl(t, "8.0.0", writeReport(t, "pass"))))
	wantJudged(t, res, Undecidable, ToolVersion)
	if res.HurlVersion != "8.0.0" {
		t.Fatalf("hurl version = %q", res.HurlVersion)
	}
}

func TestRunToolVersionUnreadable(t *testing.T) {
	for _, body := range []string{"exit 1", "echo nonsense"} {
		path := filepath.Join(t.TempDir(), "hurl")
		if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body+"\n"), 0o700); err != nil {
			t.Fatal(err)
		}
		res := runOK(t, config(path))
		wantJudged(t, res, Undecidable, ToolVersion)
		if res.HurlVersion != "" || res.Detail == "" {
			t.Fatalf("result = %+v", res)
		}
	}
}

func TestRunTimeoutIgnoresReport(t *testing.T) {
	c := config(fakeHurl(t, HurlVersion, writeReport(t, "pass")+"\nexec sleep 30"))
	c.Timeout = 2 * time.Second
	wantJudged(t, runOK(t, c), Undecidable, Timeout)
}

func TestRunCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	res, err := Run(ctx, config(fakeHurl(t, HurlVersion, writeReport(t, "pass"))))
	if err != nil {
		t.Fatal(err)
	}
	wantJudged(t, res, Undecidable, Cancelled)
}

func TestRunToolKilled(t *testing.T) {
	res := runOK(t, config(fakeHurl(t, HurlVersion, writeReport(t, "pass")+"\nkill -9 $$")))
	wantJudged(t, res, Undecidable, ToolExit)
}

func TestRunReportMissing(t *testing.T) {
	res := runOK(t, config(fakeHurl(t, HurlVersion, "echo boom >&2")))
	wantJudged(t, res, Undecidable, ReportMissing)
	if res.Detail != "boom\n" {
		t.Fatalf("detail = %q", res.Detail)
	}
}

func TestRunKeepsStderrTail(t *testing.T) {
	body := "head -c 5000 /dev/zero | tr '\\0' a >&2\necho end >&2\nexit 2"
	res := runOK(t, config(fakeHurl(t, HurlVersion, body)))
	wantJudged(t, res, Undecidable, ToolExit)
	if len(res.Detail) != tailSize || !strings.HasSuffix(res.Detail, "end\n") {
		t.Fatalf("detail length = %d", len(res.Detail))
	}
}

func TestRunCleansEnvironment(t *testing.T) {
	log := filepath.Join(t.TempDir(), "env")
	parentConfig := t.TempDir()
	t.Setenv("HURL_NO_ASSERT", "true")
	t.Setenv("XDG_CONFIG_HOME", parentConfig)
	t.Setenv("http_proxy", "http://127.0.0.1:9")
	runOK(t, config(fakeHurl(t, HurlVersion, "env > "+log)))

	env := map[string]string{}
	for _, line := range readLines(t, log) {
		name, value, _ := strings.Cut(line, "=")
		env[name] = value
	}
	// PWD, OLDPWD, SHLVL, _는 셸이 만든다.
	allowed := []string{"PATH", "TMPDIR", "HOME", "XDG_CONFIG_HOME", "PWD", "OLDPWD", "SHLVL", "_"}
	for name := range env {
		if !slices.Contains(allowed, name) {
			t.Errorf("child got %s", name)
		}
	}
	if env["HOME"] == "" || env["HOME"] == os.Getenv("HOME") || env["XDG_CONFIG_HOME"] == parentConfig {
		t.Fatalf("HOME=%q XDG_CONFIG_HOME=%q", env["HOME"], env["XDG_CONFIG_HOME"])
	}
}

func TestRunUsesFreshReportDir(t *testing.T) {
	log := filepath.Join(t.TempDir(), "dirs")
	c := config(fakeHurl(t, HurlVersion, `echo "$report" >> `+log+"\n"+writeReport(t, "pass")))
	runOK(t, c)
	runOK(t, c)
	dirs := readLines(t, log)
	if len(dirs) != 2 || dirs[0] == dirs[1] {
		t.Fatalf("report dirs = %q", dirs)
	}
	for _, dir := range dirs {
		if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("report dir remains: %s (%v)", dir, err)
		}
	}
}

// Hurl이 HOME에 만든 이름은 임시 폴더를 지우지 못한 오류에 그대로 들어간다.
func TestRunNeutralizesCleanupLog(t *testing.T) {
	tmp := t.TempDir()
	hurl := fakeHurl(t, HurlVersion, `dir="$HOME/`+neutraltest.CommandText+`"
mkdir "$dir" && : > "$dir/file" && chmod 500 "$dir"
`+writeReport(t, "pass"))
	t.Setenv("TMPDIR", tmp)
	t.Cleanup(func() {
		dirs, err := filepath.Glob(filepath.Join(tmp, "deploycheck-*", "home", "x *"))
		if err != nil || len(dirs) != 1 {
			t.Errorf("남은 폴더 = %q, err = %v", dirs, err)
		}
		for _, dir := range dirs {
			_ = os.Chmod(dir, 0o700) //nolint:gosec // 임시 디렉터리를 지울 수 있게 되돌림
		}
	})
	out := neutraltest.CaptureLog(t)
	if res := runOK(t, config(hurl)); res.Verdict != Pass {
		t.Errorf("result = %+v", res)
	}
	if !strings.Contains(out.String(), "remove temp dir: ") {
		t.Errorf("log = %q", out)
	}
	neutraltest.Check(t, out.String())
}

func TestRunRejectsTarget(t *testing.T) {
	for _, target := range []string{
		"", "127.0.0.1:8080", "ftp://127.0.0.1", "http://", "http://:8080", "http://u:secret@127.0.0.1",
		"http://127.0.0.1/api", "http://127.0.0.1?a=1", "http://127.0.0.1?", "http://127.0.0.1#x", "http://127.0.0.1:port",
	} {
		c := config("hurl")
		c.Target = target
		_, err := Run(context.Background(), c)
		if !errors.Is(err, ErrInput) {
			t.Errorf("target %q: err = %v", target, err)
		} else if strings.Contains(err.Error(), "secret") {
			t.Errorf("error leaks the target: %v", err)
		}
	}
}

func TestRunRejectsInput(t *testing.T) {
	noHurl := t.TempDir()
	if err := os.Mkdir(filepath.Join(noHurl, "dir.hurl"), 0o700); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*Config){
		"zero timeout":    func(c *Config) { c.Timeout = 0 },
		"missing suite":   func(c *Config) { c.Suite = filepath.Join(noHurl, "none") },
		"suite is a file": func(c *Config) { c.Suite = "testdata/suite/pass/smoke.hurl" },
		"no hurl files":   func(c *Config) { c.Suite = noHurl },
	} {
		c := config("hurl")
		change(&c)
		if _, err := Run(context.Background(), c); !errors.Is(err, ErrInput) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}

func TestRunRecordsSuite(t *testing.T) {
	res := runOK(t, config(fakeHurl(t, HurlVersion, writeReport(t, "pass"))))
	wantJudged(t, res, Pass, "")
	if !strings.HasPrefix(res.SuiteDigest, "sha256:") || res.ExpectedSource != "human" || res.Files[0].DeclaredRequests != 2 {
		t.Fatalf("result = %+v", res)
	}
}

func TestRunRejectsLintViolation(t *testing.T) {
	ran := filepath.Join(t.TempDir(), "ran")
	c := config(fakeHurl(t, HurlVersion, "touch "+ran))
	c.Suite = "../suite/testdata/violations/option/svc"
	_, err := Run(context.Background(), c)
	if !errors.Is(err, ErrInput) || !strings.Contains(err.Error(), "svc/skip.hurl:3: option: ") {
		t.Fatalf("err = %v", err)
	}
	if _, err := os.Stat(ran); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("hurl ran: %v", err)
	}
}
