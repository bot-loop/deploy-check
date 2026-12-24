package run

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/bot-loop/deploy-check/internal/neutral"
	"github.com/bot-loop/deploy-check/runid"
	"github.com/bot-loop/deploy-check/suite"
)

// HurlVersion은 판정하는 Hurl 버전이다. 보고서 형식이 버전에 묶여 있어 다른 버전은 판정하지 않는다.
const HurlVersion = "8.1.0"

const (
	versionTimeout = 10 * time.Second
	requestTimeout = "30s"
	waitDelay      = 5 * time.Second
	tailSize       = 2 << 10
)

// Config는 실행 한 번의 입력이다.
type Config struct {
	Suite    string        // 기대값 디렉터리
	Target   string        // http(s)://호스트[:포트]
	HurlPath string        // 이름이면 PATH에서 찾음
	Timeout  time.Duration // Hurl 실행의 상한. Probe.Wait는 따로 센다
	Probe    *Probe        // nil이면 버전을 확인하지 않음
	RunID    runid.ID      // 비어 있어도 됨
}

// ErrInput은 실행 전에 거부한 입력이다.
var ErrInput = errors.New("입력 오류")

// Run은 ErrInput으로 감싼 오류와 임시 폴더를 만들지 못한 오류만 돌려준다.
// 도구 실패는 Result.Verdict로 나온다.
func Run(ctx context.Context, c Config) (Result, error) {
	target, err := ParseTarget(c.Target)
	if err != nil {
		return Result{}, err
	}
	if c.Timeout <= 0 {
		return Result{}, fmt.Errorf("%w: timeout은 0보다 커야 함", ErrInput)
	}
	if c.Probe != nil {
		if err := c.Probe.Check(); err != nil {
			return Result{}, err
		}
	}
	expect, err := LoadSuite(c.Suite)
	if err != nil {
		return Result{}, err
	}
	suiteAbs, err := filepath.Abs(c.Suite)
	if err != nil {
		return Result{}, err
	}

	tmp, err := os.MkdirTemp("", "deploycheck-*")
	if err != nil {
		return Result{}, err
	}
	defer func() {
		if err := os.RemoveAll(tmp); err != nil {
			// TMPDIR 값과 Hurl이 만든 파일 이름이 섞인다.
			log.Printf("remove temp dir: %s", neutral.Text(err.Error()))
		}
	}()
	// 자식은 Suite에서 실행되므로 경로를 절대 경로로 넘긴다.
	if tmp, err = filepath.Abs(tmp); err != nil {
		return Result{}, err
	}
	home := filepath.Join(tmp, "home")
	if err := os.Mkdir(home, 0o700); err != nil {
		return Result{}, err
	}

	res := NewResult(suiteAbs, expect)
	res.RunID, res.Target = c.RunID, target
	h := hurl{
		path:  c.HurlPath,
		suite: suiteAbs,
		// HURL_* 변수와 설정 파일은 단언을 끌 수 있어 필요한 변수만 넘긴다.
		env: []string{
			"PATH=" + os.Getenv("PATH"),
			"TMPDIR=" + os.TempDir(),
			"HOME=" + home,
			"XDG_CONFIG_HOME=" + home,
		},
		reportDir: filepath.Join(tmp, "report"),
	}
	if c.Probe != nil {
		if last, err := c.Probe.wait(ctx, target); err != nil {
			res.Verdict, res.Reason, res.Detail = Undecidable, VersionMismatch, last
			if !errors.Is(err, errVersion) {
				res.Reason = Cancelled
			}
			res.FinishedAt = time.Now().UTC()
			return res, nil
		}
	}
	runCtx, cancel := context.WithTimeout(ctx, c.Timeout)
	defer cancel()
	out := h.run(ctx, runCtx, target, expect.Files)
	res.HurlVersion = out.version
	res.Verdict, res.Reason, res.Detail = out.judged.Verdict, out.judged.Reason, out.detail
	if out.judged.Files != nil {
		res.Files = out.judged.Files
	}
	if c.Probe != nil {
		recheck(ctx, *c.Probe, target, &res)
	}
	res.FinishedAt = time.Now().UTC()
	return res, nil
}

// recheck는 실행 중에 대상 버전이 바뀌었으면 통과와 실패를 판정 불가로 바꾼다.
func recheck(ctx context.Context, p Probe, target string, res *Result) {
	value, err := p.read(ctx, target)
	if err == nil && value == p.Want {
		res.VersionChecked = true
		return
	}
	if res.Verdict == Undecidable {
		return
	}
	res.Verdict, res.Reason, res.Detail = Undecidable, VersionMismatch, seen(value, err)
	if ctx.Err() != nil {
		res.Reason = Cancelled
	}
}

// ParseTarget은 대상 주소를 검사하고 http(s)://호스트[:포트] 모양으로 돌려준다.
func ParseTarget(raw string) (string, error) {
	u, err := url.Parse(raw)
	// 입력에 비밀번호가 있을 수 있어 오류 문구에 원문을 싣지 않는다.
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil ||
		(u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.ForceQuery || strings.Contains(raw, "#") {
		return "", fmt.Errorf("%w: target은 http(s)://호스트[:포트] 형식이어야 함", ErrInput)
	}
	return u.Scheme + "://" + u.Host, nil
}

// NewResult는 판정 전의 결과다. dir은 expect를 읽은 기대값 디렉터리의 절대 경로다.
func NewResult(dir string, expect suite.Suite) Result {
	return Result{
		SchemaVersion:  schemaVersion,
		Service:        filepath.Base(dir),
		SuiteDigest:    expect.Digest,
		ExpectedSource: expect.Meta.ExpectedSource,
		StartedAt:      time.Now().UTC(),
		Files:          []FileResult{},
	}
}

// LoadSuite는 lint를 통과한 기대값만 돌려준다.
func LoadSuite(dir string) (suite.Suite, error) {
	s, violations, err := suite.Load(dir)
	if err != nil {
		return suite.Suite{}, fmt.Errorf("%w: suite: %w", ErrInput, err)
	}
	if violations = append(violations, s.Lint()...); len(violations) > 0 {
		var lines strings.Builder
		for _, v := range violations {
			lines.WriteString("\n" + v.String())
		}
		return suite.Suite{}, fmt.Errorf("%w: suite lint 위반 %d건%s", ErrInput, len(violations), lines.String())
	}
	return s, nil
}

type hurl struct {
	path      string
	suite     string
	env       []string
	reportDir string
}

type outcome struct {
	version string
	detail  string
	judged  Result
}

func undecidable(version string, reason Reason, detail string) outcome {
	return outcome{version: version, detail: detail, judged: Result{Verdict: Undecidable, Reason: reason}}
}

// interrupted는 호출한 쪽의 취소와 실행 상한 초과를 구분한다.
func interrupted(parent, runCtx context.Context) (Reason, bool) {
	switch {
	case parent.Err() != nil:
		return Cancelled, true
	case runCtx.Err() != nil:
		return Timeout, true
	}
	return "", false
}

func (h hurl) run(parent, runCtx context.Context, target string, files []suite.File) outcome {
	path, err := exec.LookPath(h.path)
	if err == nil {
		path, err = filepath.Abs(path)
	}
	if err != nil {
		return undecidable("", ToolMissing, err.Error())
	}

	version, err := h.version(runCtx, path)
	if version != "" && version != HurlVersion {
		return undecidable(version, ToolVersion, fmt.Sprintf("hurl %s, want %s", version, HurlVersion))
	}
	if reason, ok := interrupted(parent, runCtx); ok {
		return undecidable(version, reason, "")
	}
	if err != nil {
		return undecidable("", ToolVersion, err.Error())
	}

	args := []string{
		"--test", "--jobs", "1", "--no-color", "--max-time", requestTimeout,
		"--report-json", h.reportDir, "--variable", "base_url=" + target,
	}
	for _, f := range files {
		args = append(args, "./"+f.Name)
	}
	var stderr tail
	cmd := h.command(runCtx, path, &stderr, args...)
	err = cmd.Run()
	if reason, ok := interrupted(parent, runCtx); ok {
		return undecidable(version, reason, stderr.String())
	}
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		return undecidable(version, ToolExit, err.Error())
	}

	report, err := readReport(filepath.Join(h.reportDir, "report.json"))
	if err != nil {
		return undecidable(version, ReportInvalid, err.Error())
	}
	out := outcome{version: version, judged: judge(cmd.ProcessState.ExitCode(), files, report)}
	if out.judged.Verdict == Undecidable {
		out.detail = stderr.String()
	}
	return out
}

func (h hurl) command(ctx context.Context, path string, stderr io.Writer, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Dir = h.suite
	cmd.Env = h.env
	cmd.Stderr = stderr
	cmd.WaitDelay = waitDelay
	return cmd
}

// version은 `hurl --version` 첫 줄 "hurl <버전> (...)"의 버전을 읽는다.
func (h hurl) version(ctx context.Context, path string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, versionTimeout)
	defer cancel()
	out, err := h.command(ctx, path, nil, "--version").Output()
	if err != nil {
		return "", fmt.Errorf("hurl --version: %w", err)
	}
	line, _, _ := strings.Cut(string(out), "\n")
	fields := strings.Fields(line)
	if len(fields) < 2 || fields[0] != "hurl" {
		return "", errors.New("hurl --version: unexpected output")
	}
	return fields[1], nil
}

// readReport는 보고서가 없으면 nil을 돌려준다. 상한보다 1바이트 더 읽어 초과를 judge에 알린다.
func readReport(path string) (data []byte, err error) {
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	return io.ReadAll(io.LimitReader(f, maxReport+1))
}

// tail은 쓴 내용의 마지막 tailSize 바이트만 보관한다.
type tail struct{ b []byte }

func (t *tail) Write(p []byte) (int, error) {
	t.b = append(t.b, p...)
	if over := len(t.b) - tailSize; over > 0 {
		t.b = t.b[over:]
	}
	return len(p), nil
}

func (t *tail) String() string { return strings.ToValidUTF8(string(t.b), "") }
