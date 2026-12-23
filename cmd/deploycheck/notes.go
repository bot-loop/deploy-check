package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/bot-loop/bot-record/record"
	"github.com/bot-loop/deploy-check/merged"
	"github.com/bot-loop/deploy-check/notes"
	"github.com/bot-loop/deploy-check/run"
	"github.com/bot-loop/deploy-check/runrecord"
)

const (
	notesFile    = "notes.json"
	markdownFile = "notes.md"
	// maxLink는 노트에 넣는 주소의 바이트 상한이다. 긴 주소 하나가 notes.md의 65,536바이트를 넘기지 않게 한다.
	maxLink = 2048
)

func notesCommand(ctx context.Context, args []string, getenv func(string) string, stdout, stderr io.Writer) int {
	var repo, from, to string
	var cmd runrecord.Command
	fs := flag.NewFlagSet("deploycheck notes", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&repo, "repo", "", "source repository, owner/name (required)")
	fs.StringVar(&from, "from", "", "previously deployed ref (required)")
	fs.StringVar(&to, "to", "", "deployed ref (required)")
	result := fs.String("result", "", "result.json of the deployed version (required)")
	checkURL := fs.String("check-url", "", "https link to the check result (required)")
	rulesPath := fs.String("rules", "", "classification rules YAML (default: built-in notes/rules.yaml)")
	fs.StringVar(&cmd.BotVersion, "bot-version", "", "version of this bot (required)")
	fs.StringVar(&cmd.Trigger, "trigger", "", "human, schedule, interject or bot (required)")
	fs.StringVar(&cmd.DataScope, "data-scope", "", "data at the target, internal only (required)")
	out := fs.String("out", "out", "directory for notes.json, notes.md and spans.jsonl")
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
	// 이번 실행이 노트를 남기지 못해도 이전 노트가 읽히지 않게 먼저 지운다.
	if err := errors.Join(run.RemoveFile(*out, notesFile), run.RemoveFile(*out, markdownFile)); err != nil {
		return fail(exitRecord, err)
	}
	if repo == "" || from == "" || to == "" || *result == "" || *checkURL == "" {
		return fail(exitUsage, errors.New("--repo, --from, --to, --result and --check-url are required\n"+usage))
	}
	if err := errors.Join(
		runrecord.CheckCaller(cmd.BotVersion, cmd.Trigger, cmd.DataScope),
		merged.CheckRepo(repo), merged.CheckRef(from), merged.CheckRef(to),
		checkLink("--check-url", *checkURL),
	); err != nil {
		return fail(exitUsage, err)
	}
	server := getenv("GITHUB_SERVER_URL")
	if server != "" {
		if err := checkLink("GITHUB_SERVER_URL", server); err != nil {
			return fail(exitUsage, err)
		}
	}
	res, err := checkedResult(*result)
	if err != nil {
		return fail(exitUsage, err)
	}
	rules, err := notes.LoadRules(*rulesPath)
	if err != nil {
		return fail(exitUsage, err)
	}
	api, _, err := githubClient(getenv)
	if err != nil {
		return fail(exitUsage, err)
	}

	cmd.Kind, cmd.ExpectedSource, cmd.RuleVersion = "notes", "rule", rules.Digest
	cmd.Service, cmd.TargetVersion = res.Service, res.TargetVersion
	cmd.StartedAt = time.Now().UTC()
	changes, err := merged.Between(ctx, api, repo, from, to, merged.Options{})
	cmd.FinishedAt = time.Now().UTC()
	if err != nil {
		switch {
		case errors.Is(err, merged.ErrNotAhead):
			cmd.Reason = run.RangeNotAhead
		case errors.Is(err, merged.ErrLimit):
			cmd.Reason = run.RangeLimit
		default:
			cmd.Reason = run.GitHubAPI
		}
		_, _ = fmt.Fprintf(stdout, "notes: not written%s\n", reasonSuffix(cmd.Reason))
		code := fail(exitUndecidable, fmt.Errorf("notes: %w", err))
		if err := appendNotesSpan(*out, cmd); err != nil {
			return fail(exitRecord, err)
		}
		return code
	}

	n := notes.Build(rules, changes, res, *checkURL)
	n.Repository, n.ServerURL = repo, server
	count := 0
	for _, s := range n.Sections {
		count += len(s.PullRequests)
	}
	cmd.Extra = record.Span{
		"bot.deploy_check.notes_count":         count,
		"bot.deploy_check.direct_commit_count": n.DirectCommits,
	}
	if err := saveNotes(*out, cmd, n); err != nil {
		return fail(exitRecord, err)
	}
	_, _ = fmt.Fprintf(stdout, "notes: %d pull requests, %d direct commits\n", count, n.DirectCommits)
	return exitPass
}

// checkLink는 노트에 링크로 넣을 주소를 본다. 노트는 여럿이 읽으므로 사용자 정보가 있는 주소를 받지 않는다.
func checkLink(name, raw string) error {
	if len(raw) > maxLink {
		return fmt.Errorf("%s는 %d바이트 이하여야 함", name, maxLink)
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil ||
		strings.ContainsFunc(raw, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) {
		// 값에 비밀이 섞일 수 있어 오류에 넣지 않는다.
		return fmt.Errorf("%s는 사용자 정보와 공백이 없는 https 주소여야 함", name)
	}
	return nil
}

// checkedResult는 path의 result.json을 읽는다. 판정은 가리지 않는다.
func checkedResult(path string) (run.Result, error) {
	var res run.Result
	data, err := os.ReadFile(path)
	if err != nil {
		return res, err
	}
	if err := json.Unmarshal(data, &res); err != nil {
		return res, fmt.Errorf("%s: %w", path, err)
	}
	if res.SchemaVersion != 1 || res.Service == "" || res.TargetVersion == "" ||
		!slices.Contains([]run.Verdict{run.Pass, run.Fail, run.Undecidable}, res.Verdict) {
		return res, fmt.Errorf("%s: result.json이 아님", path)
	}
	return res, nil
}

func appendNotesSpan(dir string, cmd runrecord.Command) error {
	span, err := runrecord.CommandSpan(cmd)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return err
	}
	return runrecord.Append(filepath.Join(dir, "spans.jsonl"), span)
}

// saveNotes는 span을 남긴 실행만 notes.json과 notes.md를 갖게 한다. 하나만 남기지 않는다.
func saveNotes(dir string, cmd runrecord.Command, n notes.Notes) (err error) {
	pending, err := run.PrepareJSON(dir, notesFile, n)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "."+markdownFile+"-*")
	if err != nil {
		return errors.Join(err, pending.Discard())
	}
	_, werr := tmp.WriteString(n.Markdown())
	err = errors.Join(werr, tmp.Close())
	if err == nil {
		err = appendNotesSpan(dir, cmd)
	}
	markdown := filepath.Join(dir, markdownFile)
	if err == nil {
		err = os.Rename(tmp.Name(), markdown)
	}
	if err != nil {
		return errors.Join(err, os.Remove(tmp.Name()), pending.Discard())
	}
	if err := pending.Commit(); err != nil {
		return errors.Join(err, os.Remove(markdown))
	}
	return nil
}
