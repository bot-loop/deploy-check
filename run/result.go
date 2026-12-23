// Package run은 기대값 Hurl 파일을 대상에 실행하고 JSON 보고를 규칙으로 판정한다.
package run

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/bot-loop/deploy-check/runid"
)

// Verdict는 실행이나 파일 하나의 판정이다.
type Verdict string

const (
	Pass        Verdict = "pass"
	Fail        Verdict = "fail"
	Undecidable Verdict = "undecidable"
)

// Reason은 판정 불가의 이유 코드다.
type Reason string

const (
	ToolMissing    Reason = "tool_missing"
	ToolVersion    Reason = "tool_version"
	ToolExit       Reason = "tool_exit"
	Cancelled      Reason = "cancelled"
	Timeout        Reason = "timeout"
	ReportMissing  Reason = "report_missing"
	ReportInvalid  Reason = "report_invalid"
	ReportMismatch Reason = "report_mismatch"
	RuntimeError   Reason = "runtime_error"
	NoAssert       Reason = "no_assert"
	EntriesMissing Reason = "entries_missing"

	VersionMismatch Reason = "version_mismatch"
	JobCreate       Reason = "job_create"
	JobAPI          Reason = "job_api"
	JobTimeout      Reason = "job_timeout"
	JobPod          Reason = "job_pod"
	JobResult       Reason = "job_result"
	DBCreate        Reason = "db_create"
	TargetStart     Reason = "target_start"
	TargetExit      Reason = "target_exit"
	RequestError    Reason = "request_error"
	BaselineNoisy   Reason = "baseline_unstable"
	ResponseLimit   Reason = "response_limit"
	NoComparable    Reason = "no_comparable"
	LogEmpty        Reason = "log_empty"
	LogRotated      Reason = "log_rotated"
	LogUnreadable   Reason = "log_unreadable"
	LogLimit        Reason = "log_limit"
	NoPreviousPass  Reason = "no_previous_pass"
	RangeNotAhead   Reason = "range_not_ahead"
	RangeLimit      Reason = "range_limit"
	GitHubAPI       Reason = "github_api"
	RefInvalid      Reason = "ref_invalid"
	SummaryEmpty    Reason = "summary_empty"
	CompareMissing  Reason = "compare_missing"
)

// Reasons는 이유 코드 전체다. docs/report-format.md의 표와 대조한다.
func Reasons() []Reason {
	return []Reason{
		ToolMissing, ToolVersion, ToolExit, Cancelled, Timeout, ReportMissing, ReportInvalid, ReportMismatch,
		RuntimeError, NoAssert, EntriesMissing, VersionMismatch, JobCreate, JobAPI, JobTimeout, JobPod, JobResult,
		DBCreate, TargetStart, TargetExit, RequestError, BaselineNoisy, ResponseLimit, NoComparable,
		LogEmpty, LogRotated, LogUnreadable, LogLimit, NoPreviousPass, RangeNotAhead, RangeLimit, GitHubAPI,
		RefInvalid, SummaryEmpty, CompareMissing,
	}
}

const (
	schemaVersion = 1
	resultFile    = "result.json"
)

// Result는 result.json의 내용이다.
type Result struct {
	SchemaVersion  int          `json:"schema_version"`
	Service        string       `json:"service"`
	Target         string       `json:"target"`
	TargetVersion  string       `json:"target_version"` // 호출한 쪽이 준 값. 응답에서 읽지 않음
	SuiteDigest    string       `json:"suite_digest"`
	ExpectedSource string       `json:"expected_source"`
	HurlVersion    string       `json:"hurl_version"` // 실제로 읽은 값. 못 읽었으면 ""
	StartedAt      time.Time    `json:"started_at"`
	FinishedAt     time.Time    `json:"finished_at"`
	Verdict        Verdict      `json:"verdict"`
	Reason         Reason       `json:"reason,omitempty"` // Undecidable일 때만
	Detail         string       `json:"detail,omitempty"`
	Files          []FileResult `json:"files"`
	RunID          runid.ID     `json:"run_id,omitempty"`
	VersionChecked bool         `json:"version_checked"`         // 대상의 응답에서 버전을 확인함
	CleanupError   string       `json:"cleanup_error,omitempty"` // Job이나 DB를 지우지 못한 이유
	ImageDigest    string       `json:"image_digest,omitempty"`  // 설정 저장소에서 읽은 sha256:<64자>
	ConfigSHA      string       `json:"config_sha,omitempty"`    // 확인을 시작시킨 설정 저장소 커밋
}

// FileResult는 .hurl 파일 하나의 판정이다.
type FileResult struct {
	Name             string    `json:"name"`
	Verdict          Verdict   `json:"verdict"`
	Reason           Reason    `json:"reason,omitempty"`
	Requests         int       `json:"requests"`          // 실행된 요청 수
	DeclaredRequests int       `json:"declared_requests"` // 파일에 적힌 요청 수
	Asserts          int       `json:"asserts"`
	Failures         []Failure `json:"failures,omitempty"`
}

// Failure는 실패한 단언 하나다.
type Failure struct {
	Request int    `json:"request"` // 파일 안의 요청 순서, 1부터
	Line    int    `json:"line"`
	Message string `json:"message"`
}

// RemoveResult는 dir에 남은 이전 result.json을 지운다. 없으면 아무 일도 하지 않는다.
func RemoveResult(dir string) error { return RemoveFile(dir, resultFile) }

// RemoveFile은 dir에 남은 이전 출력 파일 name을 지운다. 없으면 아무 일도 하지 않는다.
func RemoveFile(dir, name string) error {
	err := os.Remove(filepath.Join(dir, name))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

// Pending은 임시 파일에 썼고 아직 제 이름이 아닌 출력이다.
type Pending struct{ tmp, path string }

// PrepareResult는 r을 result.json이 될 임시 파일에 쓴다.
func PrepareResult(dir string, r Result) (*Pending, error) { return PrepareJSON(dir, resultFile, r) }

// PrepareJSON은 v를 dir의 임시 파일(권한 0600)에 쓴다. Commit하면 name이 된다. Commit이나 Discard로 끝내야 한다.
func PrepareJSON(dir, name string, v any) (*Pending, error) {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return nil, err
	}
	tmp, err := os.CreateTemp(dir, "."+name+"-*")
	if err != nil {
		return nil, err
	}
	p := &Pending{tmp: tmp.Name(), path: filepath.Join(dir, name)}
	_, werr := tmp.Write(append(data, '\n'))
	if err := errors.Join(werr, tmp.Close()); err != nil {
		return nil, errors.Join(err, p.Discard())
	}
	return p, nil
}

// Commit은 임시 파일의 이름을 출력 파일 이름으로 바꾼다. 실패하면 임시 파일을 지운다.
func (p *Pending) Commit() error {
	if err := os.Rename(p.tmp, p.path); err != nil {
		return errors.Join(err, p.Discard())
	}
	return nil
}

// Discard는 임시 파일을 지운다.
func (p *Pending) Discard() error { return os.Remove(p.tmp) }
