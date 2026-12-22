package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/bot-loop/bot-record/record"
	"github.com/bot-loop/deploy-check/merged"
	"github.com/bot-loop/deploy-check/notes"
	"github.com/bot-loop/deploy-check/run"
	"github.com/bot-loop/deploy-check/runrecord"
	"github.com/bot-loop/deploy-check/summary"
)

// summarizeCommand는 모델을 부르지 않는다. 요청 파일을 쓰거나, 모델이 돌려준 응답 파일을 검사해 노트에 넣는다.
func summarizeCommand(ctx context.Context, args []string, getenv func(string) string, stdout, stderr io.Writer) int {
	var cmd runrecord.Command
	fs := flag.NewFlagSet("deploycheck summarize", flag.ContinueOnError)
	fs.SetOutput(stderr)
	notesPath := fs.String("notes", "", "notes.json written by the notes command (required)")
	requestOut := fs.String("request-out", "", "write the model request to this file")
	response := fs.String("response", "", "model response JSON to check")
	fs.StringVar(&cmd.BotVersion, "bot-version", "", "version of this bot (required with --response)")
	fs.StringVar(&cmd.Trigger, "trigger", "", "human, schedule, interject or bot (required with --response)")
	fs.StringVar(&cmd.DataScope, "data-scope", "", "data at the target, internal only (required with --response)")
	out := fs.String("out", "out", "directory for notes.json, notes.md and spans.jsonl (with --response)")
	if err := fs.Parse(args); err != nil {
		return exitUsage
	}
	fail := func(code int, err error) int {
		_, _ = fmt.Fprintf(stderr, "deploycheck: %s\n", neutralize.Replace(err.Error()))
		return code
	}
	if fs.NArg() > 0 {
		return fail(exitUsage, fmt.Errorf("unexpected argument %q", fs.Arg(0)))
	}
	if *notesPath == "" || (*requestOut == "") == (*response == "") {
		return fail(exitUsage, errors.New("--notes and one of --request-out or --response are required\n"+usage))
	}
	if *requestOut != "" {
		count, code, err := writeRequest(*notesPath, *requestOut)
		if err != nil {
			return fail(code, err)
		}
		_, _ = fmt.Fprintf(stdout, "summarize: request with %d pull requests\n", count)
		return exitPass
	}

	if err := runrecord.CheckCaller(cmd.BotVersion, cmd.Trigger, cmd.DataScope); err != nil {
		return fail(exitUsage, err)
	}
	server := getenv("GITHUB_SERVER_URL")
	if server != "" {
		if err := checkLink("GITHUB_SERVER_URL", server); err != nil {
			return fail(exitUsage, err)
		}
	}
	n, err := readNotes(*notesPath)
	if err != nil {
		return fail(exitUsage, err)
	}
	n.ServerURL = server

	cmd.Kind, cmd.ExpectedSource, cmd.RuleVersion = "summary", "rule", n.RulesDigest
	cmd.Service, cmd.TargetVersion = n.Service, n.TargetVersion
	cmd.StartedAt = time.Now().UTC()
	result, resp, err := summary.Run(ctx, summary.Recorded{Path: *response}, summaryItems(n))
	cmd.FinishedAt = time.Now().UTC()
	if err != nil && !errors.Is(err, summary.ErrResponse) {
		return fail(exitUsage, err)
	}
	cmd.Extra = modelAttributes(resp)
	if err != nil {
		// 검사한 문장이 없다. 규칙으로 만든 노트는 그대로 둔다.
		cmd.Reason = run.SummaryEmpty
		_, _ = fmt.Fprintf(stdout, "summarize: not written%s\n", reasonSuffix(cmd.Reason))
		code := fail(exitUndecidable, fmt.Errorf("summarize: %w", err))
		if err := appendNotesSpan(*out, cmd); err != nil {
			return fail(exitRecord, err)
		}
		return code
	}

	n.Summary = &result
	code := exitPass
	if len(result.Sentences) == 0 {
		cmd.Reason, code = run.SummaryEmpty, exitUndecidable
	}
	cmd.Extra["bot.deploy_check.summary_kept"] = len(result.Sentences)
	cmd.Extra["bot.deploy_check.summary_removed"] = len(result.Removed)
	if err := saveNotes(*out, cmd, n); err != nil {
		return fail(exitRecord, err)
	}
	_, _ = fmt.Fprintf(stdout, "summarize: %d sentences kept, %d removed%s\n",
		len(result.Sentences), len(result.Removed), reasonSuffix(cmd.Reason))
	return code
}

// writeRequest는 notesPath의 PR로 모델 요청 파일을 쓴다. 실패하면 종료 코드를 함께 돌려준다.
func writeRequest(notesPath, path string) (count, code int, err error) {
	// 이전 요청을 지우므로 입력 파일을 가리키면 거부한다.
	in, inErr := os.Stat(notesPath)
	old, oldErr := os.Stat(path)
	if inErr == nil && oldErr == nil && os.SameFile(in, old) {
		return 0, exitUsage, errors.New("--request-out은 --notes와 다른 파일이어야 함")
	}
	dir, name := filepath.Dir(path), filepath.Base(path)
	if err := run.RemoveFile(dir, name); err != nil {
		return 0, exitRecord, err
	}
	n, err := readNotes(notesPath)
	if err != nil {
		return 0, exitUsage, err
	}
	req, err := summary.NewRequest(summaryItems(n))
	if err != nil {
		return 0, exitUsage, err
	}
	pending, err := run.PrepareJSON(dir, name, req)
	if err != nil {
		return 0, exitRecord, err
	}
	if err := pending.Commit(); err != nil {
		return 0, exitRecord, err
	}
	return len(req.Data), exitPass, nil
}

// readNotes는 notes 명령이 쓴 notes.json을 읽는다. notes.md에 이스케이프 없이 넣는 값은 다시 검사한다.
// 모르는 필드가 있으면 다시 쓸 때 사라지므로 거부한다.
func readNotes(path string) (notes.Notes, error) {
	var n notes.Notes
	f, err := os.Open(path)
	if err != nil {
		return n, err
	}
	defer func() { _ = f.Close() }()
	dec := json.NewDecoder(f)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&n); err != nil {
		return n, fmt.Errorf("%s: %w", path, err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return n, fmt.Errorf("%s: JSON 값은 하나여야 함", path)
	}
	if n.SchemaVersion != 1 || n.Service == "" || n.TargetVersion == "" || n.RulesDigest == "" ||
		!slices.Contains([]run.Verdict{run.Pass, run.Fail, run.Undecidable}, n.Check.Verdict) {
		return n, fmt.Errorf("%s: notes.json이 아님", path)
	}
	if err := errors.Join(
		merged.CheckRepo(n.Repository), merged.CheckRef(n.From), merged.CheckRef(n.To),
		checkLink("check.url", n.Check.URL),
	); err != nil {
		return n, fmt.Errorf("%s: %w", path, err)
	}
	return n, nil
}

// summaryItems는 n의 PR을 노트의 순서로 늘어놓는다.
func summaryItems(n notes.Notes) []summary.Item {
	var items []summary.Item
	for _, s := range n.Sections {
		for _, p := range s.PullRequests {
			items = append(items, summary.Item{Number: p.Number, Section: p.Section, Title: p.Title, Body: p.Body})
		}
	}
	return items
}

// modelAttributes는 응답에 값이 있는 gen_ai 속성만 만든다.
func modelAttributes(r summary.Response) record.Span {
	s := record.Span{}
	for k, v := range map[string]string{record.ProviderName: r.Provider, record.RequestModel: r.Model} {
		if v != "" {
			s[k] = v
		}
	}
	for k, v := range map[string]int{record.InputTokens: r.InputTokens, record.OutputTokens: r.OutputTokens} {
		if v > 0 {
			s[k] = v
		}
	}
	return s
}
