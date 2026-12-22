// Package run은 기대값 Hurl 파일을 대상에 실행하고 JSON 보고를 규칙으로 판정한다.
package run

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"time"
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
)

const (
	schemaVersion = 1
	resultFile    = "result.json"
)

// Result는 result.json의 내용이다.
type Result struct {
	SchemaVersion  int          `json:"schema_version"`
	Service        string       `json:"service"`
	Target         string       `json:"target"`
	SuiteDigest    string       `json:"suite_digest"`
	ExpectedSource string       `json:"expected_source"`
	HurlVersion    string       `json:"hurl_version"` // 실제로 읽은 값. 못 읽었으면 ""
	StartedAt      time.Time    `json:"started_at"`
	FinishedAt     time.Time    `json:"finished_at"`
	Verdict        Verdict      `json:"verdict"`
	Reason         Reason       `json:"reason,omitempty"` // Undecidable일 때만
	Detail         string       `json:"detail,omitempty"`
	Files          []FileResult `json:"files"`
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
func RemoveResult(dir string) error {
	err := os.Remove(filepath.Join(dir, resultFile))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

// WriteResult는 dir/result.json을 권한 0600으로 쓴다. 임시 파일에 쓴 뒤 이름을 바꾼다.
func WriteResult(dir string, r Result) (err error) {
	data, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "."+resultFile+"-*")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, os.Remove(tmp.Name()))
		}
	}()
	_, werr := tmp.Write(append(data, '\n'))
	if err := errors.Join(werr, tmp.Close()); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), filepath.Join(dir, resultFile))
}
