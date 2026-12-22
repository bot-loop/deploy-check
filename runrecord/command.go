package runrecord

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/bot-loop/bot-record/record"
	"github.com/bot-loop/deploy-check/run"
)

var commandKinds = []string{"compare", "suspects", "notes", "summary"}

// commandKeys는 CommandSpan이 정하는 속성이다. 값이 비어 넣지 않은 속성도 Extra로는 못 넣는다.
var commandKeys = []string{
	record.BotID, record.BotVersion, record.Trigger, record.TaskKey, record.ExecutionStatus, record.DataScope,
	record.ExpectedSource, record.RuleVersion, record.LatencyMs,
	kind, service, targetVersion, verdict, reason,
}

// Command는 기대값 확인이 아닌 명령 실행 한 번의 사실이다.
type Command struct {
	BotVersion, Trigger, DataScope, TargetVersion string // Check와 같은 규칙
	Kind                                          string // compare, suspects, notes, summary
	Service                                       string
	Verdict                                       run.Verdict // 판정이 없는 명령은 ""
	Reason                                        run.Reason
	ExpectedSource                                string // compare는 previous_run, 나머지는 rule
	RuleVersion                                   string // 요청 파일이나 규칙 파일의 "sha256:<hex>"
	StartedAt, FinishedAt                         time.Time
	Extra                                         record.Span // bot.deploy_check.*와 gen_ai.*만
}

// CommandSpan은 c를 record.Span으로 만들고 검사한다. 하나라도 어긋나면 span 없이 오류를 돌려준다.
func CommandSpan(c Command) (record.Span, error) {
	errs := []error{Check(Run{
		BotVersion: c.BotVersion, Trigger: c.Trigger, DataScope: c.DataScope, TargetVersion: c.TargetVersion,
	})}
	if !slices.Contains(commandKinds, c.Kind) {
		errs = append(errs, fmt.Errorf("모르는 kind: %q", c.Kind))
	}
	for _, f := range []struct{ name, value string }{
		{"service", c.Service}, {"expected_source", c.ExpectedSource}, {"rule_version", c.RuleVersion},
	} {
		if f.value == "" {
			errs = append(errs, fmt.Errorf("배포 확인 필수 값 없음: %s", f.name))
		}
	}

	status := "success"
	if c.Verdict == run.Undecidable || c.Reason != "" {
		status = "undecidable"
	}
	s := record.Span{
		record.BotID:           botID,
		record.BotVersion:      c.BotVersion,
		record.Trigger:         c.Trigger,
		record.DataScope:       c.DataScope,
		record.ExecutionStatus: status,
		record.TaskKey:         c.Service + "@" + c.TargetVersion,
		record.ExpectedSource:  c.ExpectedSource,
		record.RuleVersion:     c.RuleVersion,
		record.LatencyMs:       c.FinishedAt.Sub(c.StartedAt).Milliseconds(),
		kind:                   c.Kind,
		service:                c.Service,
		targetVersion:          c.TargetVersion,
	}
	if c.Verdict != "" {
		s[verdict] = string(c.Verdict)
	}
	if c.Reason != "" {
		s[reason] = string(c.Reason)
	}
	for _, k := range slices.Sorted(maps.Keys(c.Extra)) {
		switch {
		case slices.Contains(commandKeys, k):
			errs = append(errs, fmt.Errorf("extra가 정해진 속성과 겹침: %s", k))
		case !strings.HasPrefix(k, "bot.deploy_check.") && !strings.HasPrefix(k, "gen_ai."):
			errs = append(errs, fmt.Errorf("extra에 넣을 수 없는 속성: %s", k))
		default:
			s[k] = c.Extra[k]
		}
	}

	errs = append(errs, s.Validate(nil))
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	return s, nil
}
