package run

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"strings"

	"github.com/bot-loop/deploy-check/suite"
)

const maxReport = 32 << 20

// report.json의 모양. 누락을 구분해야 하는 필드는 포인터로 읽는다.
type reportFile struct {
	Filename *string        `json:"filename"`
	Success  *bool          `json:"success"`
	Entries  *[]reportEntry `json:"entries"`
}

type reportEntry struct {
	Index   *int            `json:"index"`
	Asserts *[]reportAssert `json:"asserts"`
}

type reportAssert struct {
	Success *bool  `json:"success"`
	Line    *int   `json:"line"`
	Message string `json:"message"`
}

// judge는 종료 코드와 보고서로 판정을 정한다. files는 요청한 파일(이름순)이고
// report가 nil이면 보고서가 없는 것이다. Result의 Verdict, Reason, Files만 채운다.
func judge(exitCode int, files []suite.File, report []byte) Result {
	undecidable := func(reason Reason) Result {
		return Result{Verdict: Undecidable, Reason: reason, Files: []FileResult{}}
	}
	// 0 성공, 3 실행 오류, 4 단언 오류. 그 밖의 코드와 신호 종료(-1)는 보고서를 읽지 않는다.
	if exitCode != 0 && exitCode != 3 && exitCode != 4 {
		return undecidable(ToolExit)
	}
	if report == nil {
		return undecidable(ReportMissing)
	}
	parsed, err := parseReport(report)
	if err != nil {
		return undecidable(ReportInvalid)
	}

	byName := make(map[string]reportFile, len(parsed))
	for _, f := range parsed {
		name := filepath.Clean(*f.Filename)
		requested := slices.ContainsFunc(files, func(s suite.File) bool { return s.Name == name })
		if _, dup := byName[name]; dup || !requested {
			return undecidable(ReportMismatch)
		}
		byName[name] = f
	}
	if len(byName) != len(files) {
		return undecidable(ReportMismatch)
	}
	anyFailed := slices.ContainsFunc(parsed, func(f reportFile) bool { return !*f.Success })
	// 종료 코드 0은 모든 파일 성공, 3과 4는 실패한 파일이 있다는 뜻이다.
	if (exitCode == 0) == anyFailed {
		return undecidable(ReportMismatch)
	}

	res := Result{Verdict: Pass, Files: make([]FileResult, 0, len(files))}
	for _, file := range files {
		fr := judgeFile(file, byName[file.Name])
		res.Files = append(res.Files, fr)
		switch {
		case fr.Verdict == Fail:
			res.Verdict, res.Reason = Fail, ""
		case fr.Verdict == Undecidable && res.Verdict == Pass:
			res.Verdict, res.Reason = Undecidable, fr.Reason
		}
	}
	return res
}

func parseReport(data []byte) ([]reportFile, error) {
	if len(data) > maxReport {
		return nil, errors.New("report too large")
	}
	var files []reportFile
	if err := json.Unmarshal(data, &files); err != nil {
		return nil, err
	}
	missing := errors.New("report field missing")
	for _, f := range files {
		if f.Filename == nil || f.Success == nil || f.Entries == nil {
			return nil, missing
		}
		for _, e := range *f.Entries {
			if e.Index == nil || e.Asserts == nil {
				return nil, missing
			}
			for _, a := range *e.Asserts {
				if a.Success == nil || a.Line == nil {
					return nil, missing
				}
			}
		}
	}
	return files, nil
}

func judgeFile(file suite.File, f reportFile) FileResult {
	// 재시도한 요청은 같은 index로 이어서 남는다. 마지막 것만 유효하다.
	var entries []reportEntry
	for _, e := range *f.Entries {
		if n := len(entries); n > 0 && *entries[n-1].Index == *e.Index {
			entries[n-1] = e
			continue
		}
		entries = append(entries, e)
	}

	res := FileResult{Name: file.Name, DeclaredRequests: len(file.Entries), Requests: len(entries)}
	indexes := make(map[int]bool, len(entries))
	for _, e := range entries {
		indexes[*e.Index] = true
	}
	unchecked := len(entries) == 0
	for _, e := range entries {
		res.Asserts += len(*e.Asserts)
		unchecked = unchecked || len(*e.Asserts) == 0
		for _, a := range *e.Asserts {
			if !*a.Success {
				res.Failures = append(res.Failures, Failure{
					Request: *e.Index, Line: *a.Line, Message: strings.TrimSpace(a.Message),
				})
			}
		}
	}

	switch {
	case *f.Success && len(res.Failures) > 0:
		res.Verdict, res.Reason = Undecidable, ReportMismatch
	case len(res.Failures) > 0:
		res.Verdict = Fail
	case !*f.Success:
		// 연결 실패, 요청 시간 초과, 캡처 실패는 실패 단언 없이 success: false로 남는다.
		res.Verdict, res.Reason = Undecidable, RuntimeError
	case unchecked:
		res.Verdict, res.Reason = Undecidable, NoAssert
	case len(indexes) != res.DeclaredRequests:
		// 실패한 파일은 첫 실패에서 멈추므로 통과한 파일만 요청 수를 대조한다.
		res.Verdict, res.Reason = Undecidable, EntriesMissing
	default:
		res.Verdict = Pass
	}
	return res
}
