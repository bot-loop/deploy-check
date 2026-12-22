package deployverify

import (
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/bot-loop/deploy-check/run"
)

func TestParseTask(t *testing.T) {
	data, err := os.ReadFile("testdata/task.json")
	if err != nil {
		t.Fatal(err)
	}
	t.Run("unknown_field", func(t *testing.T) {
		task, err := ParseTask(data)
		if err != nil || task.ID != "task-1" || task.EventRef != "events/1" || task.Deadline.Year() != 2099 {
			t.Errorf("task = %+v, err = %v", task, err)
		}
	})
	for name, edit := range map[string][2]string{
		"other_bot":      {`"deploy-verify"`, `"review-bot"`},
		"customer_data":  {`"internal"`, `"customer"`},
		"trigger":        {`"bot",`, `"cron",`},
		"no_task_id":     {`"task-1"`, `""`},
		"no_bot_version": {`"0.2.0"`, `""`},
		"no_deadline":    {`"deadline"`, `"x_deadline"`},
		"no_event_ref":   {`"events/1"`, `""`},
		"broken":         {`{`, `[`},
	} {
		t.Run(name, func(t *testing.T) {
			body := strings.Replace(string(data), edit[0], edit[1], 1)
			if _, err := ParseTask([]byte(body)); !errors.Is(err, run.ErrInput) {
				t.Errorf("err = %v", err)
			}
		})
	}
}
