package compare

import (
	"time"

	"github.com/bot-loop/deploy-check/run"
)

const (
	maxReportValue = 200
	clipped        = "...(잘림)"
)

// Report는 compare.json의 내용이다.
type Report struct {
	SchemaVersion  int             `json:"schema_version"`
	Service        string          `json:"service"`
	TargetVersion  string          `json:"target_version"`
	RequestsDigest string          `json:"requests_digest"`
	Repeat         int             `json:"repeat"`
	StartedAt      time.Time       `json:"started_at"`
	FinishedAt     time.Time       `json:"finished_at"`
	Verdict        run.Verdict     `json:"verdict"`
	Reason         run.Reason      `json:"reason,omitempty"` // Undecidable일 때 첫 판정 불가 요청의 이유, 없으면 로그의 이유
	Requests       []RequestResult `json:"requests"`
	Logs           *LogReport      `json:"logs,omitempty"`
}

// RequestResult는 요청 하나의 판정이다.
type RequestResult struct {
	Name        string       `json:"name"`
	Method      string       `json:"method"`
	Path        string       `json:"path"`
	Verdict     run.Verdict  `json:"verdict"`
	Reason      run.Reason   `json:"reason,omitempty"`
	Cause       string       `json:"cause,omitempty"` // request_error의 원인
	Compared    int          `json:"compared"`        // 잡음이 아닌 사실의 수
	Noise       []string     `json:"noise"`           // "body:/now value"
	Differences []Difference `json:"differences"`
}

// Difference는 새 버전에서만 달라진 사실의 타입이나 값이다.
type Difference struct {
	Field     string `json:"field"` // "body:/total"
	Part      string `json:"part"`  // type, value
	Seen      int    `json:"seen"`  // 반복 가운데 나온 횟수
	Primary   string `json:"primary"`
	Secondary string `json:"secondary"`
	Candidate string `json:"candidate"`
}

// clip은 보고에 싣는 필드 이름과 값을 maxReportValue 글자로 자른다.
func clip(s string) string {
	n := 0
	for i := range s {
		if n == maxReportValue {
			return s[:i] + clipped
		}
		n++
	}
	return s
}

// overall은 실패가 하나라도 있으면 실패, 없고 판정 불가가 있으면 판정 불가, 그 밖은 통과다.
func overall(requests []RequestResult) (run.Verdict, run.Reason) {
	verdict, reason := run.Pass, run.Reason("")
	for _, r := range requests {
		switch r.Verdict {
		case run.Fail:
			return run.Fail, ""
		case run.Undecidable:
			if verdict == run.Pass {
				verdict, reason = run.Undecidable, r.Reason
			}
		}
	}
	return verdict, reason
}
