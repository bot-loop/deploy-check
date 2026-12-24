package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"slices"
	"time"

	"github.com/bot-loop/deploy-check/isolate"
	"github.com/bot-loop/deploy-check/run"
	"github.com/bot-loop/deploy-check/runrecord"
)

const (
	adminURLEnv = "DEPLOYCHECK_DB_ADMIN_URL"
	runURLEnv   = "DEPLOYCHECK_DB_RUN_URL"
)

func isolatedCommand(ctx context.Context, args []string, getenv func(string) string, stdout, stderr io.Writer) int {
	return isolateCommand(ctx, args, getenv, stdout, stderr, isolate.Run)
}

func isolateCommand(ctx context.Context, args []string, getenv func(string) string, stdout, stderr io.Writer,
	r func(context.Context, isolate.Config) (run.Result, error),
) int {
	var c isolate.Config
	var rec runrecord.Run
	fs := newFlagSet("deploycheck isolated", stderr)
	fs.StringVar(&c.Run.Suite, "suite", "", "expectation directory, expect/<service> (required)")
	fs.StringVar(&c.Template, "db-template", "", "template database to clone (required)")
	fs.StringVar(&c.Run.HurlPath, "hurl", "hurl", "hurl executable")
	fs.DurationVar(&c.Run.Timeout, "timeout", 2*time.Minute, "limit for the hurl run, at most 30m")
	out := fs.String("out", "out", "directory for result.json and spans.jsonl")
	fs.StringVar(&rec.TargetVersion, "target-version", "", "version of the program (required)")
	fs.StringVar(&rec.BotVersion, "bot-version", "", "version of this bot (required)")
	fs.StringVar(&rec.Trigger, "trigger", "", "human, schedule, interject or bot (required)")
	fs.StringVar(&rec.DataScope, "data-scope", "", "data in the template, internal only (required)")
	// -- 뒤는 프로그램과 그 인자라 플래그로 읽지 않는다.
	var program []string
	separator := slices.Index(args, "--")
	if separator >= 0 {
		args, program = args[:separator], args[separator+1:]
	}
	parseErr := fs.Parse(args)
	if errors.Is(parseErr, flag.ErrHelp) {
		return exitUsage
	}
	fail := func(code int, err error) int {
		printError(stderr, err.Error())
		return code
	}
	// run처럼 인자를 보기 전에 지운다. --를 빠뜨렸으면 남는 인자부터는 프로그램의 것이라 그 뒤의 --out은 쓰지 않는다.
	dir := *out
	if parseErr != nil || separator >= 0 {
		dir = flagValue(fs, args, "out")
	}
	if err := removeRunOutputs(dir); err != nil {
		return fail(exitRecord, err)
	}
	if parseErr != nil {
		return exitUsage
	}
	if fs.NArg() > 0 {
		return fail(exitUsage, fmt.Errorf("unexpected argument %q", fs.Arg(0)))
	}
	if c.Run.Suite == "" || c.Template == "" || len(program) == 0 {
		return fail(exitUsage, errors.New("--suite, --db-template and -- <program> are required\n"+usage))
	}
	if err := runrecord.Check(rec); err != nil {
		return fail(exitUsage, err)
	}
	c.AdminURL, c.RunURL = getenv(adminURLEnv), getenv(runURLEnv)
	if c.AdminURL == "" || c.RunURL == "" {
		return fail(exitUsage, fmt.Errorf("%s and %s are required", adminURLEnv, runURLEnv))
	}
	c.Program, c.Args = program[0], program[1:]

	res, err := r(ctx, c)
	if errors.Is(err, run.ErrInput) {
		return fail(exitUsage, err)
	}
	if err != nil {
		return fail(exitRecord, err)
	}
	res.TargetVersion = rec.TargetVersion
	printResult(stdout, res)
	if res.CleanupError != "" {
		printError(stderr, res.CleanupError+". deploycheck db-sweep으로 지움")
	}
	rec.Result = res
	if err := save(*out, rec); err != nil {
		return fail(exitRecord, err)
	}
	return exitCode(res.Verdict)
}
