// Package runrecord는 배포 확인 실행 한 번을 bot-record의 record.Span으로 만들어 JSON Lines 파일에 남긴다.
package runrecord

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/bot-loop/bot-record/record"
	"github.com/bot-loop/deploy-check/run"
)

// botID는 bot-runtime 봇 정의의 id다.
const botID = "deploy-verify"

// record가 이름을 정하지 않은 배포 확인 전용 속성.
const (
	service       = "bot.deploy_check.service"
	targetVersion = "bot.deploy_check.target_version"
	verdict       = "bot.deploy_check.verdict"
	reason        = "bot.deploy_check.reason"
)

// record.Span.Validate가 요구하지 않는 속성.
var deployRequired = []string{record.ExpectedSource, record.RuleVersion, service, targetVersion, verdict}

// Run은 배포 확인 실행 한 번의 사실이다. 빈 값은 속성에 넣지 않는다.
type Run struct {
	BotVersion    string
	Trigger       string
	DataScope     string
	TargetVersion string
	Result        run.Result
}

// Check는 실행 전에 알 수 있는 인자를 검사한다.
func Check(r Run) error {
	var errs []error
	if r.BotVersion == "" {
		errs = append(errs, errors.New("--bot-version is required"))
	}
	if !slices.Contains([]string{"human", "schedule", "interject", "bot"}, r.Trigger) {
		errs = append(errs, errors.New("--trigger must be one of human, schedule, interject, bot"))
	}
	// 실패 문구에 응답 값이 들어가므로 고객 데이터 대상은 실행하지 않는다.
	if r.DataScope != "internal" {
		errs = append(errs, errors.New("--data-scope must be internal"))
	}
	if r.TargetVersion == "" {
		errs = append(errs, errors.New("--target-version is required"))
	}
	return errors.Join(errs...)
}

// Span은 r을 record.Span으로 만들고 검사한다. 하나라도 어긋나면 span 없이 오류를 돌려준다.
// 응답 값이 섞일 수 있는 실패 문구, detail, 대상 주소는 넣지 않는다.
func Span(r Run) (record.Span, error) {
	res := r.Result
	s := record.Span{
		record.BotID:     botID,
		record.LatencyMs: res.FinishedAt.Sub(res.StartedAt).Milliseconds(),
	}
	// bot.execution_status는 봇 실행의 상태다. 대상이 기대값에 실패한 실행도 success다.
	var status string
	switch res.Verdict {
	case run.Pass, run.Fail:
		status = "success"
	case run.Undecidable:
		status = "undecidable"
		s[reason] = string(res.Reason)
	}
	for k, v := range map[string]string{
		record.BotVersion:      r.BotVersion,
		record.Trigger:         r.Trigger,
		record.ExecutionStatus: status,
		record.DataScope:       r.DataScope,
		record.ExpectedSource:  res.ExpectedSource,
		record.RuleVersion:     res.SuiteDigest,
		service:                res.Service,
		targetVersion:          r.TargetVersion,
		verdict:                string(res.Verdict),
	} {
		if v != "" {
			s[k] = v
		}
	}
	// 같은 배포를 다시 확인하면 같은 task_key를 갖는다.
	if res.Service != "" && r.TargetVersion != "" {
		s[record.TaskKey] = res.Service + "@" + r.TargetVersion
	}

	errs := []error{s.Validate(nil)}
	for _, k := range deployRequired {
		if _, ok := s[k]; !ok {
			errs = append(errs, fmt.Errorf("배포 확인 필수 속성 없음: %s", k))
		}
	}
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	return s, nil
}

// Append는 s를 path 끝에 JSON 한 줄로 붙인다. 폴더가 없으면 만든다.
func Append(path string, s record.Span) (err error) {
	line, err := json.Marshal(s)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	_, err = f.Write(append(line, '\n'))
	return err
}
