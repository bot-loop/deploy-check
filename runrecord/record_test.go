package runrecord

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/bot-loop/bot-record/record"
	"github.com/bot-loop/deploy-check/run"
)

func valid() Run {
	start := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	return Run{
		BotVersion:    "0.1.0",
		Trigger:       "human",
		DataScope:     "internal",
		TargetVersion: "v2",
		Result: run.Result{
			Service:        "demo",
			SuiteDigest:    "sha256:abc",
			ExpectedSource: "human",
			StartedAt:      start,
			FinishedAt:     start.Add(1500 * time.Millisecond),
			Verdict:        run.Pass,
		},
	}
}

// decode는 JSON 줄을 bot-record의 해석기로 다시 읽는다.
func decode(t *testing.T, line string) record.Span {
	t.Helper()
	r, err := record.DecodeRun(strings.NewReader(`{"attrs":` + line + `}`))
	if err != nil {
		t.Fatal(err)
	}
	return r.Attrs
}

func readLines(t *testing.T, path string) []record.Span {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasSuffix(data, []byte("\n")) {
		t.Fatalf("줄 끝 없음: %q", data)
	}
	var spans []record.Span
	for _, line := range strings.Split(strings.TrimSuffix(string(data), "\n"), "\n") {
		spans = append(spans, decode(t, line))
	}
	return spans
}

func span(t *testing.T, r Run) record.Span {
	t.Helper()
	s, err := Span(r)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestSpanValidates(t *testing.T) {
	path := filepath.Join(t.TempDir(), "out", "spans.jsonl")
	if err := Append(path, span(t, valid())); err != nil {
		t.Fatal(err)
	}
	got := readLines(t, path)
	if len(got) != 1 {
		t.Fatalf("줄 수 = %d", len(got))
	}
	if err := got[0].Validate(nil); err != nil {
		t.Fatalf("Validate 실패: %v", err)
	}
	want := record.Span{
		record.BotID:                       "deploy-verify",
		record.BotVersion:                  "0.1.0",
		record.Trigger:                     "human",
		record.TaskKey:                     "demo@v2",
		record.ExecutionStatus:             "success",
		record.DataScope:                   "internal",
		record.ExpectedSource:              "human",
		record.RuleVersion:                 "sha256:abc",
		record.LatencyMs:                   int64(1500),
		"bot.deploy_check.service":         "demo",
		"bot.deploy_check.target_version":  "v2",
		"bot.deploy_check.verdict":         "pass",
		"bot.deploy_check.kind":            "expect",
		"bot.deploy_check.version_checked": false,
	}
	if len(got[0]) != len(want) {
		t.Errorf("속성 = %v", got[0])
	}
	for k, v := range want {
		if got[0][k] != v {
			t.Errorf("%s = %#v, want %#v", k, got[0][k], v)
		}
	}
}

func TestSpanStatus(t *testing.T) {
	for name, tc := range map[string]struct {
		verdict     run.Verdict
		reason      run.Reason
		status      string
		spanVerdict string
	}{
		"pass":           {run.Pass, "", "success", "pass"},
		"fail":           {run.Fail, "", "success", "fail"},
		"undecidable":    {run.Undecidable, run.ToolExit, "undecidable", "undecidable"},
		"timeout_reason": {run.Undecidable, run.Timeout, "undecidable", "undecidable"},
	} {
		t.Run(name, func(t *testing.T) {
			r := valid()
			r.Result.Verdict, r.Result.Reason = tc.verdict, tc.reason
			s := span(t, r)
			if s[record.ExecutionStatus] != tc.status || s["bot.deploy_check.verdict"] != tc.spanVerdict {
				t.Errorf("span = %v", s)
			}
			got, ok := s["bot.deploy_check.reason"]
			if ok != (tc.reason != "") || (ok && got != string(tc.reason)) {
				t.Errorf("reason = %v (%v)", got, ok)
			}
		})
	}
}

func TestSpanInvalid(t *testing.T) {
	for name, tc := range map[string]struct {
		mutate func(*Run)
		want   string
	}{
		"bad_trigger":        {func(r *Run) { r.Trigger = "cron" }, record.Trigger},
		"no_trigger":         {func(r *Run) { r.Trigger = "" }, record.Trigger},
		"no_bot_version":     {func(r *Run) { r.BotVersion = "" }, record.BotVersion},
		"no_data_scope":      {func(r *Run) { r.DataScope = "" }, record.DataScope},
		"negative_latency":   {func(r *Run) { r.Result.FinishedAt = r.Result.StartedAt.Add(-time.Second) }, record.LatencyMs},
		"no_target_version":  {func(r *Run) { r.TargetVersion = "" }, "bot.deploy_check.target_version"},
		"no_expected_source": {func(r *Run) { r.Result.ExpectedSource = "" }, record.ExpectedSource},
		"no_suite_digest":    {func(r *Run) { r.Result.SuiteDigest = "" }, record.RuleVersion},
		"no_service":         {func(r *Run) { r.Result.Service = "" }, "bot.deploy_check.service"},
		"no_verdict":         {func(r *Run) { r.Result.Verdict = "" }, "bot.deploy_check.verdict"},
	} {
		t.Run(name, func(t *testing.T) {
			r := valid()
			tc.mutate(&r)
			s, err := Span(r)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q 포함", err, tc.want)
			}
			if s != nil {
				t.Errorf("실패했는데 span이 있음: %v", s)
			}
		})
	}
}

func TestSpanOmitsFailureMessages(t *testing.T) {
	r := valid()
	r.Result.Verdict = run.Fail
	r.Result.Target = "http://secret-target"
	r.Result.Detail = "secret-detail"
	r.Result.Files = []run.FileResult{{Name: "a.hurl", Failures: []run.Failure{{Message: "secret-message"}}}}
	line, err := json.Marshal(span(t, r))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(line), "secret") {
		t.Errorf("span = %s", line)
	}
}

func TestCheck(t *testing.T) {
	if err := Check(valid()); err != nil {
		t.Fatal(err)
	}
	for _, trigger := range []string{"schedule", "interject", "bot"} {
		r := valid()
		r.Trigger = trigger
		if err := Check(r); err != nil {
			t.Errorf("%s: %v", trigger, err)
		}
	}
	for name, tc := range map[string]struct {
		mutate func(*Run)
		want   string
	}{
		"no_bot_version":    {func(r *Run) { r.BotVersion = "" }, "--bot-version"},
		"no_trigger":        {func(r *Run) { r.Trigger = "" }, "--trigger"},
		"bad_trigger":       {func(r *Run) { r.Trigger = "cron" }, "--trigger"},
		"no_data_scope":     {func(r *Run) { r.DataScope = "" }, "--data-scope"},
		"customer":          {func(r *Run) { r.DataScope = "customer" }, "--data-scope"},
		"no_target_version": {func(r *Run) { r.TargetVersion = "" }, "--target-version"},
	} {
		r := valid()
		tc.mutate(&r)
		if err := Check(r); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}

func TestAppendKeepsEarlierLines(t *testing.T) {
	path := filepath.Join(t.TempDir(), "spans.jsonl")
	for _, verdict := range []run.Verdict{run.Pass, run.Fail} {
		r := valid()
		r.Result.Verdict = verdict
		if err := Append(path, span(t, r)); err != nil {
			t.Fatal(err)
		}
	}
	got := readLines(t, path)
	if len(got) != 2 || got[0]["bot.deploy_check.verdict"] != "pass" || got[1]["bot.deploy_check.verdict"] != "fail" {
		t.Errorf("spans = %v", got)
	}
}

func TestAppendCreatesOwnerOnlyFile(t *testing.T) {
	// umask가 그룹과 기타의 권한을 지우면 넓은 권한으로 만들어도 드러나지 않는다.
	old := syscall.Umask(0)
	t.Cleanup(func() { syscall.Umask(old) })
	path := filepath.Join(t.TempDir(), "out", "spans.jsonl")
	if err := Append(path, span(t, valid())); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0o600 {
		t.Errorf("perm = %o, want 600", got)
	}
}

func TestAppendReportsWriteError(t *testing.T) {
	if err := Append(t.TempDir(), record.Span{}); err == nil {
		t.Fatal("폴더에 쓰기는 실패해야 함")
	}
}

func TestSpanRunAttributes(t *testing.T) {
	r := valid()
	r.Result.RunID, r.Result.VersionChecked, r.Result.CleanupError = "0123456789abcdef", true, "secret-error"
	s := span(t, r)
	if s["bot.deploy_check.run_id"] != "0123456789abcdef" || s["bot.deploy_check.version_checked"] != true ||
		s["bot.deploy_check.cleanup"] != "failed" {
		t.Errorf("span = %v", s)
	}
}

func TestSpanJobReasonWithoutSuite(t *testing.T) {
	for _, reason := range []run.Reason{run.JobCreate, run.JobAPI, run.JobTimeout, run.JobPod, run.JobResult, run.Cancelled} {
		r := valid()
		r.Result.Verdict, r.Result.Reason = run.Undecidable, reason
		r.Result.ExpectedSource, r.Result.SuiteDigest = "", ""
		s := span(t, r)
		if _, ok := s[record.ExpectedSource]; ok || s[record.ExecutionStatus] != "undecidable" {
			t.Errorf("%s: span = %v", reason, s)
		}
	}
	// 다른 이유와 판정에는 기대값 출처가 필요하다.
	for _, tc := range []struct {
		verdict run.Verdict
		reason  run.Reason
		digest  string
	}{
		{run.Undecidable, run.VersionMismatch, ""},
		{run.Undecidable, run.ToolExit, ""},
		{run.Undecidable, run.Cancelled, "sha256:abc"},
		{run.Pass, run.JobResult, ""},
	} {
		r := valid()
		r.Result.Verdict, r.Result.Reason = tc.verdict, tc.reason
		r.Result.ExpectedSource, r.Result.SuiteDigest = "", tc.digest
		if _, err := Span(r); err == nil {
			t.Errorf("%s/%s: 기대값 출처 없이 통과", tc.verdict, tc.reason)
		}
	}
}

// Attributes는 런타임이 채우는 필수 속성 여섯 개를 넣지 않는다.
func TestAttributesLeavesRequiredToCaller(t *testing.T) {
	s := Attributes(run.Result{Service: "demo", TargetVersion: "v2", Verdict: run.Pass, SuiteDigest: "sha256:0"})
	for _, k := range []string{record.BotID, record.BotVersion, record.Trigger, record.TaskKey, record.ExecutionStatus, record.DataScope} {
		if _, ok := s[k]; ok {
			t.Errorf("%s가 있음", k)
		}
	}
	if s["bot.deploy_check.service"] != "demo" || s["bot.deploy_check.target_version"] != "v2" || s[record.RuleVersion] != "sha256:0" {
		t.Errorf("attributes = %v", s)
	}
}
