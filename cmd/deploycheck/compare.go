package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"time"

	"github.com/bot-loop/bot-record/record"
	"github.com/bot-loop/deploy-check/compare"
	"github.com/bot-loop/deploy-check/run"
	"github.com/bot-loop/deploy-check/runrecord"
)

const compareFile = "compare.json"

func compareCommand(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	var c compare.Config
	var cmd runrecord.Command
	fs := flag.NewFlagSet("deploycheck compare", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&c.Primary, "primary", "", "URL of the current version (required)")
	fs.StringVar(&c.Secondary, "secondary", "", "URL of a second instance of the current version (required)")
	fs.StringVar(&c.Candidate, "candidate", "", "URL of the new version (required)")
	requests := fs.String("requests", "", "requests file (required)")
	fs.StringVar(&c.TargetVersion, "target-version", "", "version deployed at the candidate (required)")
	fs.StringVar(&cmd.BotVersion, "bot-version", "", "version of this bot (required)")
	fs.StringVar(&cmd.Trigger, "trigger", "", "human, schedule, interject or bot (required)")
	fs.StringVar(&cmd.DataScope, "data-scope", "", "data at the targets, internal only (required)")
	fs.IntVar(&c.Repeat, "repeat", 3, "times each request is sent, 1 to 10")
	fs.DurationVar(&c.Timeout, "timeout", 5*time.Minute, "limit for the whole comparison")
	fs.BoolVar(&c.AllowWrites, "allow-writes", false, "send requests other than GET and HEAD")
	var logs compare.LogConfig
	fs.StringVar(&logs.Primary, "primary-log", "", "JSON Lines log of primary, given with the other two")
	fs.StringVar(&logs.Secondary, "secondary-log", "", "JSON Lines log of secondary")
	fs.StringVar(&logs.Candidate, "candidate-log", "", "JSON Lines log of candidate")
	fs.StringVar(&logs.Field, "log-field", "event", "field that names the kind of a log line")
	fs.DurationVar(&logs.Settle, "log-settle", 2*time.Second, "wait for logs after the last request, 0 to 1m")
	out := fs.String("out", "out", "directory for compare.json and spans.jsonl")
	if err := fs.Parse(args); err != nil {
		return exitUsage
	}
	fail := func(code int, err error) int {
		_, _ = fmt.Fprintf(stderr, "deploycheck: %v\n", err)
		return code
	}
	if fs.NArg() > 0 {
		return fail(exitUsage, fmt.Errorf("unexpected argument %q", fs.Arg(0)))
	}
	// 이번 실행이 결과를 남기지 못해도 이전 통과 결과가 읽히지 않게 먼저 지운다.
	if err := run.RemoveFile(*out, compareFile); err != nil {
		return fail(exitRecord, err)
	}
	if c.Primary == "" || c.Secondary == "" || c.Candidate == "" || *requests == "" {
		return fail(exitUsage, errors.New("--primary, --secondary, --candidate and --requests are required\n"+usage))
	}
	// 일부만 주면 compare.Run이 거부한다.
	if logs.Primary != "" || logs.Secondary != "" || logs.Candidate != "" {
		c.Logs = &logs
	}
	cmd.TargetVersion = c.TargetVersion
	if err := runrecord.Check(runrecord.Run{
		BotVersion: cmd.BotVersion, Trigger: cmd.Trigger, DataScope: cmd.DataScope, TargetVersion: cmd.TargetVersion,
	}); err != nil {
		return fail(exitUsage, err)
	}
	var err error
	if c.Requests, err = compare.LoadRequests(*requests); err != nil {
		return fail(exitUsage, err)
	}

	report, err := compare.Run(ctx, c)
	if err != nil {
		return fail(exitUsage, err)
	}
	printReport(stdout, report)
	if err := saveReport(*out, cmd, report); err != nil {
		return fail(exitRecord, err)
	}
	return exitCode(report.Verdict)
}

// saveReport는 span을 남긴 실행만 compare.json을 갖게 한다. 응답 값은 span에 넣지 않는다.
func saveReport(dir string, cmd runrecord.Command, report compare.Report) error {
	differences, noise := 0, 0
	for _, r := range report.Requests {
		differences += len(r.Differences)
		noise += len(r.Noise)
	}
	cmd.Kind, cmd.ExpectedSource = "compare", "previous_run"
	cmd.Service, cmd.RuleVersion = report.Service, report.RequestsDigest
	cmd.Verdict, cmd.Reason = report.Verdict, report.Reason
	cmd.StartedAt, cmd.FinishedAt = report.StartedAt, report.FinishedAt
	cmd.Extra = record.Span{
		"bot.deploy_check.difference_count": differences,
		"bot.deploy_check.noise_count":      noise,
	}
	if report.Logs != nil {
		cmd.Extra["bot.deploy_check.log_missing_count"] = len(report.Logs.Missing)
	}
	span, err := runrecord.CommandSpan(cmd)
	if err != nil {
		return err
	}
	pending, err := run.PrepareJSON(dir, compareFile, report)
	if err != nil {
		return err
	}
	if err := runrecord.Append(filepath.Join(dir, "spans.jsonl"), span); err != nil {
		return errors.Join(err, pending.Discard())
	}
	return pending.Commit()
}

// printReport의 필드 이름, 값, 로그 종류는 대상에서 온 것이라 printQuoted로 쓴다.
func printReport(w io.Writer, report compare.Report) {
	_, _ = fmt.Fprintf(w, "verdict: %s%s\n", report.Verdict, reasonSuffix(report.Reason))
	for _, r := range report.Requests {
		_, _ = fmt.Fprintf(w, "%s (%s %s): %s%s (compared %d, noise %d, differences %d)\n",
			r.Name, r.Method, r.Path, r.Verdict, reasonSuffix(r.Reason), r.Compared, len(r.Noise), len(r.Differences))
		if r.Cause != "" {
			_, _ = fmt.Fprintf(w, "  cause: %s\n", r.Cause)
		}
		for _, d := range r.Differences {
			printQuoted(w, "  ", fmt.Sprintf("%s %s (%d/%d)", d.Field, d.Part, d.Seen, report.Repeat))
			printQuoted(w, "    ", "primary: "+d.Primary)
			printQuoted(w, "    ", "secondary: "+d.Secondary)
			printQuoted(w, "    ", "candidate: "+d.Candidate)
		}
	}
	if l := report.Logs; l != nil {
		_, _ = fmt.Fprintf(w, "logs: %s%s (missing %d, added %d, noise %d, unparsed %d/%d/%d)\n",
			l.Verdict, reasonSuffix(l.Reason), len(l.Missing), len(l.Added), len(l.Noise),
			l.Unparsed.Primary, l.Unparsed.Secondary, l.Unparsed.Candidate)
		for _, kind := range l.Missing {
			printQuoted(w, "  ", "missing: "+kind)
		}
		for _, kind := range l.Added {
			printQuoted(w, "  ", "added: "+kind)
		}
	}
}
