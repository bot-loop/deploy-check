// Package deployverify는 설정 저장소 push의 task.v1을 받아 확인 Job을 실행한다.
package deployverify

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/bot-loop/deploy-check/run"
	"github.com/bot-loop/deploy-check/runrecord"
)

// botID는 bot-runtime 봇 정의의 id다.
const botID = "deploy-verify"

// Task는 task.v1에서 쓰는 필드다. 모르는 필드는 무시한다.
type Task struct {
	ID         string    `json:"task_id"`
	BotID      string    `json:"bot_id"`
	BotVersion string    `json:"bot_version"`
	Trigger    string    `json:"trigger"`
	DataScope  string    `json:"data_scope"`
	Deadline   time.Time `json:"deadline"`
	EventRef   string    `json:"event_ref"`
}

// ParseTask는 task.v1을 읽는다. 이 봇이 실행할 수 없는 작업은 run.ErrInput이다.
func ParseTask(data []byte) (Task, error) {
	var t Task
	if err := json.Unmarshal(data, &t); err != nil {
		return Task{}, fmt.Errorf("%w: task.v1: %w", run.ErrInput, err)
	}
	var errs []error
	if t.ID == "" || t.EventRef == "" || t.Deadline.IsZero() {
		errs = append(errs, errors.New("task_id, deadline, event_ref가 필요함"))
	}
	if t.BotID != botID {
		errs = append(errs, fmt.Errorf("bot_id %q는 %q가 아님", t.BotID, botID))
	}
	errs = append(errs, runrecord.CheckCaller(t.BotVersion, t.Trigger, t.DataScope))
	if err := errors.Join(errs...); err != nil {
		return Task{}, fmt.Errorf("%w: task.v1: %w", run.ErrInput, err)
	}
	return t, nil
}
