package compare

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"time"

	"github.com/bot-loop/deploy-check/run"
)

const (
	maxSettle   = time.Minute
	maxLogBytes = 64 << 20
	maxLogKinds = 1000
	markTail    = 4 << 10 // 시작 위치 앞의 내용이 그대로인지 볼 바이트 수
)

// 종류는 보고와 화면에 그대로 싣기 때문에 글자와 길이를 제한한다.
var kindPattern = regexp.MustCompile(`^[A-Za-z0-9_.:-]{1,100}$`)

// LogConfig는 로그 종류 비교의 입력이다. 로그 파일은 JSON Lines다.
type LogConfig struct {
	Primary, Secondary, Candidate string        // 버전마다 하나인 로그 파일
	Field                         string        // 종류를 담은 필드
	Settle                        time.Duration // 마지막 요청 뒤에 로그를 기다리는 시간, 0~60초
}

// LogReport는 요청을 보내는 동안 늘어난 로그의 종류 비교다. 건수와 내용은 보지 않는다.
type LogReport struct {
	Field    string      `json:"field"`
	Verdict  run.Verdict `json:"verdict"`
	Reason   run.Reason  `json:"reason,omitempty"`
	Missing  []string    `json:"missing"` // 기존 둘에는 있고 새 버전에 없음
	Added    []string    `json:"added"`   // 새 버전에만 있음. 판정에 넣지 않음
	Noise    []string    `json:"noise"`   // 기존 둘 가운데 한쪽에만 있음
	Unparsed LogCounts   `json:"unparsed"`
}

// LogCounts는 버전마다 종류를 읽지 못한 줄 수다.
type LogCounts struct {
	Primary   int `json:"primary"`
	Secondary int `json:"secondary"`
	Candidate int `json:"candidate"`
}

// logMark는 요청을 보내기 전의 로그 파일과 그 끝부분이다.
type logMark struct {
	info fs.FileInfo
	tail []byte
}

// logMarks는 primary, secondary, candidate 순서다.
type logMarks [3]logMark

func (c LogConfig) paths() [3]string { return [3]string{c.Primary, c.Secondary, c.Candidate} }

func (c LogConfig) check() error {
	switch {
	case c.Primary == "" || c.Secondary == "" || c.Candidate == "":
		return fmt.Errorf("%w: 로그 파일 셋을 함께 줘야 함", run.ErrInput)
	case c.Field == "":
		return fmt.Errorf("%w: log-field가 필요함", run.ErrInput)
	case c.Settle < 0 || c.Settle > maxSettle:
		return fmt.Errorf("%w: log-settle은 0~%s이어야 함", run.ErrInput, maxSettle)
	}
	// 같은 파일을 두 자리에 주면 빠진 종류가 나올 수 없다.
	paths := c.paths()
	for i, a := range paths {
		for _, b := range paths[i+1:] {
			if sameFile(a, b) {
				return fmt.Errorf("%w: 로그 파일 셋은 서로 달라야 함", run.ErrInput)
			}
		}
	}
	return nil
}

// sameFile은 두 경로의 표기가 같거나 링크로 같은 파일을 가리키는지 본다.
func sameFile(a, b string) bool {
	if filepath.Clean(a) == filepath.Clean(b) {
		return true
	}
	ai, aerr := os.Stat(a)
	bi, berr := os.Stat(b)
	// 없는 파일은 여기서 거부하지 않고 읽을 때 log_unreadable이 된다.
	return aerr == nil && berr == nil && os.SameFile(ai, bi)
}

// openLog는 일반 파일만 연다. FIFO는 여는 것부터 멈춘다.
func openLog(path string) (*os.File, fs.FileInfo, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, nil, fmt.Errorf("%s: 일반 파일이 아님", path)
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, nil, err
	}
	if info, err = f.Stat(); err != nil {
		return nil, nil, errors.Join(err, f.Close())
	}
	return f, info, nil
}

func markLogs(c LogConfig) (logMarks, error) {
	var marks logMarks
	for i, path := range c.paths() {
		f, info, err := openLog(path)
		if err != nil {
			return marks, err
		}
		tail := make([]byte, min(info.Size(), markTail))
		_, err = f.ReadAt(tail, info.Size()-int64(len(tail)))
		if err := errors.Join(err, f.Close()); err != nil {
			return marks, err
		}
		marks[i] = logMark{info, tail}
	}
	return marks, nil
}

// readAdded는 mark 뒤에 늘어난 바이트를 읽는다. 읽지 못하면 이유를 돌려준다.
func readAdded(path string, mark logMark) (_ []byte, reason run.Reason) {
	f, info, err := openLog(path)
	if err != nil {
		return nil, run.LogUnreadable
	}
	defer func() {
		if err := f.Close(); err != nil {
			reason = run.LogUnreadable
		}
	}()
	added := info.Size() - mark.info.Size()
	switch {
	// 다른 파일로 바뀌면 더 커도 이전 위치가 뜻이 없다.
	case added < 0 || !os.SameFile(mark.info, info):
		return nil, run.LogRotated
	case added > maxLogBytes:
		return nil, run.LogLimit
	}
	tail := int64(len(mark.tail))
	data := make([]byte, tail+added)
	// 크기를 본 뒤에 잘리면 끝까지 읽지 못한다.
	if _, err := f.ReadAt(data, mark.info.Size()-tail); errors.Is(err, io.EOF) {
		return nil, run.LogRotated
	} else if err != nil {
		return nil, run.LogUnreadable
	}
	// 같은 파일을 비우고 시작 위치보다 크게 다시 쓰면 크기로는 알 수 없다.
	if !bytes.Equal(data[:tail], mark.tail) {
		return nil, run.LogRotated
	}
	return data[tail:], ""
}

// kindsOf는 줄바꿈으로 끝난 줄의 종류와 종류를 읽지 못한 줄 수를 센다.
// 마지막 줄바꿈 뒤는 쓰는 중인 줄이라 읽지 않는다.
func kindsOf(data []byte, field string) (kinds map[string]bool, unparsed int, reason run.Reason) {
	kinds = map[string]bool{}
	for {
		line, rest, ended := bytes.Cut(data, []byte("\n"))
		if !ended {
			return kinds, unparsed, ""
		}
		data = rest
		var object map[string]json.RawMessage
		var kind string
		if json.Unmarshal(line, &object) != nil || json.Unmarshal(object[field], &kind) != nil ||
			!kindPattern.MatchString(kind) {
			unparsed++
			continue
		}
		kinds[kind] = true
		if len(kinds) > maxLogKinds {
			return kinds, unparsed, run.LogLimit
		}
	}
}

func newLogReport(field string) LogReport {
	return LogReport{Field: field, Missing: []string{}, Added: []string{}, Noise: []string{}}
}

// compareLogs는 세 파일에 늘어난 줄의 종류 유무를 비교한다.
func compareLogs(c LogConfig, marks logMarks) LogReport {
	r := newLogReport(c.Field)
	var kinds [3]map[string]bool
	unparsed := [3]*int{&r.Unparsed.Primary, &r.Unparsed.Secondary, &r.Unparsed.Candidate}
	for i, path := range c.paths() {
		data, reason := readAdded(path, marks[i])
		if reason == "" {
			kinds[i], *unparsed[i], reason = kindsOf(data, c.Field)
		}
		if reason != "" {
			r.Verdict, r.Reason = run.Undecidable, reason
			return r
		}
	}
	primary, secondary, candidate := kinds[0], kinds[1], kinds[2]
	// 한 버전이라도 종류가 없으면 로그를 받지 못한 것과 구분할 수 없다.
	if len(primary) == 0 || len(secondary) == 0 || len(candidate) == 0 {
		r.Verdict, r.Reason = run.Undecidable, run.LogEmpty
		return r
	}
	all := map[string]bool{}
	for _, k := range kinds {
		maps.Copy(all, k)
	}
	for _, kind := range slices.Sorted(maps.Keys(all)) {
		switch {
		case primary[kind] != secondary[kind]:
			r.Noise = append(r.Noise, kind)
		case primary[kind] && !candidate[kind]:
			r.Missing = append(r.Missing, kind)
		case !primary[kind] && candidate[kind]:
			r.Added = append(r.Added, kind)
		}
	}
	r.Verdict = run.Pass
	if len(r.Missing) > 0 {
		r.Verdict = run.Fail
	}
	return r
}
