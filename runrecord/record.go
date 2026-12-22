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

	kind           = "bot.deploy_check.kind"
	runID          = "bot.deploy_check.run_id"
	versionChecked = "bot.deploy_check.version_checked"
	cleanup        = "bot.deploy_check.cleanup"
)

// record.Span.Validate가 요구하지 않는 속성.
var (
	deployRequired = []string{service, targetVersion, verdict}
	suiteRequired  = []string{record.ExpectedSource, record.RuleVersion}
)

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
	errs := []error{CheckCaller(r.BotVersion, r.Trigger, r.DataScope)}
	if r.TargetVersion == "" {
		errs = append(errs, errors.New("--target-version is required"))
	}
	return errors.Join(errs...)
}

// CheckCaller는 Check에서 대상 버전을 뺀 나머지다. 버전을 알기 전에 호출한 쪽의 값을 검사할 때 쓴다.
func CheckCaller(botVersion, trigger, dataScope string) error {
	var errs []error
	if botVersion == "" {
		errs = append(errs, errors.New("--bot-version is required"))
	}
	if !slices.Contains([]string{"human", "schedule", "interject", "bot"}, trigger) {
		errs = append(errs, errors.New("--trigger must be one of human, schedule, interject, bot"))
	}
	// 실패 문구에 응답 값이 들어가므로 고객 데이터 대상은 실행하지 않는다.
	if dataScope != "internal" {
		errs = append(errs, errors.New("--data-scope must be internal"))
	}
	return errors.Join(errs...)
}

// Attributes는 res에서 나오는 배포 확인 전용 속성을 돌려준다. record.Span의 필수 속성 여섯 개는 넣지 않는다.
// 응답 값이 섞일 수 있는 실패 문구, detail, 대상 주소는 넣지 않는다.
func Attributes(res run.Result) record.Span {
	s := record.Span{
		record.LatencyMs: res.FinishedAt.Sub(res.StartedAt).Milliseconds(),
		kind:             "expect",
		versionChecked:   res.VersionChecked,
	}
	if res.CleanupError != "" {
		s[cleanup] = "failed"
	}
	if res.Verdict == run.Undecidable {
		s[reason] = string(res.Reason)
	}
	for k, v := range map[string]string{
		record.ExpectedSource: res.ExpectedSource,
		record.RuleVersion:    res.SuiteDigest,
		service:               res.Service,
		targetVersion:         res.TargetVersion,
		verdict:               string(res.Verdict),
		runID:                 string(res.RunID),
	} {
		if v != "" {
			s[k] = v
		}
	}
	return s
}

// Span은 r을 record.Span으로 만들고 검사한다. 하나라도 어긋나면 span 없이 오류를 돌려준다.
func Span(r Run) (record.Span, error) {
	res := r.Result
	// 대상 버전은 결과가 아니라 호출한 쪽이 준 값을 남긴다.
	res.TargetVersion = r.TargetVersion
	s := Attributes(res)
	s[record.BotID] = botID
	// bot.execution_status는 봇 실행의 상태다. 대상이 기대값에 실패한 실행도 success다.
	var status string
	switch res.Verdict {
	case run.Pass, run.Fail:
		status = "success"
	case run.Undecidable:
		status = "undecidable"
	}
	for k, v := range map[string]string{
		record.BotVersion:      r.BotVersion,
		record.Trigger:         r.Trigger,
		record.ExecutionStatus: status,
		record.DataScope:       r.DataScope,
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
	required := deployRequired
	if !endedWithoutSuite(res) {
		required = slices.Concat(deployRequired, suiteRequired)
	}
	for _, k := range required {
		if _, ok := s[k]; !ok {
			errs = append(errs, fmt.Errorf("배포 확인 필수 속성 없음: %s", k))
		}
	}
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	return s, nil
}

// endedWithoutSuite는 Job이 결과를 내기 전에 끝나 기대값 다이제스트를 알 수 없는 판정 불가인지 본다.
// 이런 실행도 기록이 빠지지 않아야 한다.
func endedWithoutSuite(res run.Result) bool {
	if res.Verdict != run.Undecidable {
		return false
	}
	switch res.Reason {
	case run.JobCreate, run.JobAPI, run.JobTimeout, run.JobPod, run.JobResult:
		return true
	case run.Cancelled:
		// job 명령의 취소는 결과를 받기 전이라 기대값 정보가 없다.
		return res.SuiteDigest == "" && res.ExpectedSource == ""
	}
	return false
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
