package suspects

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/bot-loop/deploy-check/run"
	"github.com/bot-loop/deploy-check/runrecord"
)

// expectSpan은 runrecord가 실제로 남기는 기대값 확인 줄을 붙인다.
func expectSpan(t *testing.T, path, service, version string, v run.Verdict) {
	t.Helper()
	span, err := runrecord.Span(runrecord.Run{
		BotVersion: "0.2.0", Trigger: "human", DataScope: "internal", TargetVersion: version,
		Result: run.Result{
			Service: service, Verdict: v, SuiteDigest: "sha256:0", ExpectedSource: "human",
			StartedAt: time.Now(), FinishedAt: time.Now(),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := runrecord.Append(path, span); err != nil {
		t.Fatal(err)
	}
}

func appendLine(t *testing.T, path, line string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(line + "\n"); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestHistoryLastPass(t *testing.T) {
	line := func(kind, version string) string {
		return `{"bot.deploy_check.service":"demo","bot.deploy_check.verdict":"pass",` +
			`"bot.deploy_check.target_version":"` + version + `"` + kind + `}`
	}
	for name, tc := range map[string]struct {
		add  func(t *testing.T, path string)
		want string
	}{
		"last":          {func(t *testing.T, p string) { expectSpan(t, p, "demo", "v2", run.Pass) }, "v2"},
		"failed":        {func(t *testing.T, p string) { expectSpan(t, p, "demo", "v2", run.Fail) }, "v1"},
		"other_service": {func(t *testing.T, p string) { expectSpan(t, p, "orders", "v9", run.Pass) }, "v1"},
		"compare_kind": {func(t *testing.T, p string) {
			appendLine(t, p, line(`,"bot.deploy_check.kind":"compare"`, "v9"))
		}, "v1"},
		"no_kind": {func(t *testing.T, p string) { appendLine(t, p, line("", "v3")) }, "v3"},
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "spans.jsonl")
			expectSpan(t, path, "demo", "v1", run.Pass)
			tc.add(t, path)
			if got, err := SpanFile(path).LastPass("demo"); err != nil || got != tc.want {
				t.Errorf("version = %q, err = %v", got, err)
			}
		})
	}
}

func TestHistoryErrors(t *testing.T) {
	dir := t.TempDir()
	if got, err := SpanDir(dir).LastPass("demo"); err != nil || got != "" {
		t.Errorf("없는 파일: %q, %v", got, err)
	}
	if _, err := SpanFile(dir).LastPass("demo"); err == nil {
		t.Error("폴더를 읽음")
	}
	path := filepath.Join(dir, "demo", "spans.jsonl")
	expectSpan(t, path, "demo", "v1", run.Pass)
	if got, err := SpanDir(dir).LastPass("demo"); err != nil || got != "v1" {
		t.Errorf("version = %q, err = %v", got, err)
	}
	appendLine(t, path, `{"bot.deploy`)
	if got, err := SpanDir(dir).LastPass("demo"); err == nil || got != "" {
		t.Errorf("깨진 줄: %q, %v", got, err)
	}
}
