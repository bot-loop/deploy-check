package runrecord

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/bot-loop/bot-record/record"
	"github.com/bot-loop/deploy-check/run"
)

func command() Command {
	start := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	return Command{
		BotVersion: "0.2.0", Trigger: "human", DataScope: "internal", TargetVersion: "v2",
		Kind: "compare", Service: "demo", Verdict: run.Pass,
		ExpectedSource: "previous_run", RuleVersion: "sha256:abc",
		StartedAt: start, FinishedAt: start.Add(1500 * time.Millisecond),
		Extra: record.Span{"bot.deploy_check.difference_count": 0},
	}
}

func TestCommandSpan(t *testing.T) {
	s, err := CommandSpan(command())
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "spans.jsonl")
	if err := Append(path, s); err != nil {
		t.Fatal(err)
	}
	got := readLines(t, path)[0]
	if err := got.Validate(nil); err != nil {
		t.Fatal(err)
	}
	for k, want := range map[string]any{
		record.TaskKey: "demo@v2", record.ExecutionStatus: "success", record.ExpectedSource: "previous_run",
		record.RuleVersion: "sha256:abc", kind: "compare", verdict: "pass",
	} {
		if got[k] != want {
			t.Errorf("%s = %v, want %v", k, got[k], want)
		}
	}
	if _, ok := got[reason]; ok {
		t.Errorf("reason이 있음: %v", got[reason])
	}
}

func TestCommandSpanStatus(t *testing.T) {
	for _, tc := range []struct {
		verdict run.Verdict
		reason  run.Reason
		status  string
	}{
		{run.Fail, "", "success"},
		{run.Undecidable, run.RequestError, "undecidable"},
		{"", "", "success"},
		{"", run.Timeout, "undecidable"},
	} {
		c := command()
		c.Verdict, c.Reason = tc.verdict, tc.reason
		s, err := CommandSpan(c)
		if err != nil {
			t.Fatal(err)
		}
		if s[record.ExecutionStatus] != tc.status {
			t.Errorf("%q %q: status = %v", tc.verdict, tc.reason, s[record.ExecutionStatus])
		}
		if _, ok := s[verdict]; ok != (tc.verdict != "") {
			t.Errorf("%q: verdict 속성 = %v", tc.verdict, s[verdict])
		}
		if tc.reason != "" && s[reason] != string(tc.reason) {
			t.Errorf("reason = %v", s[reason])
		}
	}
}

func TestCommandSpanRejectsKeys(t *testing.T) {
	for _, key := range []string{
		record.TaskKey, record.RuleVersion, verdict, reason, // 정해진 속성
		"bot.input_ref", "bot.category", "http.url", // 허용 밖
	} {
		c := command()
		c.Extra = record.Span{key: "x"}
		if s, err := CommandSpan(c); err == nil || s != nil {
			t.Errorf("%s: span = %v, err = %v", key, s, err)
		}
	}
	c := command()
	c.Extra = record.Span{"gen_ai.request.model": "m"}
	if _, err := CommandSpan(c); err != nil {
		t.Errorf("gen_ai: %v", err)
	}
}

func TestCommandSpanRequires(t *testing.T) {
	for name, break_ := range map[string]func(*Command){
		"bot_version":     func(c *Command) { c.BotVersion = "" },
		"data_scope":      func(c *Command) { c.DataScope = "customer" },
		"target_version":  func(c *Command) { c.TargetVersion = "" },
		"kind":            func(c *Command) { c.Kind = "expect" },
		"service":         func(c *Command) { c.Service = "" },
		"expected_source": func(c *Command) { c.ExpectedSource = "" },
		"rule_version":    func(c *Command) { c.RuleVersion = "" },
	} {
		c := command()
		break_(&c)
		if s, err := CommandSpan(c); err == nil || s != nil {
			t.Errorf("%s: span = %v, err = %v", name, s, err)
		}
	}
}
