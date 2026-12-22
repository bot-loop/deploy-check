package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/bot-loop/deploy-check/run"
)

func runCommand(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	var c run.Config
	fs := flag.NewFlagSet("deploycheck run", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&c.Suite, "suite", "", "expectation directory, expect/<service> (required)")
	fs.StringVar(&c.Target, "target", "", "target URL, http(s)://host[:port] (required)")
	fs.StringVar(&c.HurlPath, "hurl", "hurl", "hurl executable")
	fs.DurationVar(&c.Timeout, "timeout", 2*time.Minute, "limit for the whole run")
	out := fs.String("out", "out", "directory for result.json")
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
	if err := run.RemoveResult(*out); err != nil {
		return fail(exitRecord, err)
	}
	if c.Suite == "" || c.Target == "" {
		return fail(exitUsage, errors.New("--suite and --target are required\n"+usage))
	}

	res, err := run.Run(ctx, c)
	if errors.Is(err, run.ErrInput) {
		return fail(exitUsage, err)
	}
	if err != nil {
		return fail(exitRecord, err)
	}
	printResult(stdout, res)
	if err := run.WriteResult(*out, res); err != nil {
		return fail(exitRecord, err)
	}
	switch res.Verdict {
	case run.Pass:
		return exitPass
	case run.Fail:
		return exitFail
	default:
		return exitUndecidable
	}
}

func printResult(w io.Writer, res run.Result) {
	_, _ = fmt.Fprintf(w, "verdict: %s%s\n", res.Verdict, reasonSuffix(res.Reason))
	printQuoted(w, "  ", res.Detail)
	for _, f := range res.Files {
		_, _ = fmt.Fprintf(w, "%s: %s%s (requests %d, asserts %d)\n",
			f.Name, f.Verdict, reasonSuffix(f.Reason), f.Requests, f.Asserts)
		for _, failure := range f.Failures {
			_, _ = fmt.Fprintf(w, "  request %d, line %d\n", failure.Request, failure.Line)
			printQuoted(w, "    ", failure.Message)
		}
	}
}

func reasonSuffix(r run.Reason) string {
	if r == "" {
		return ""
	}
	return " (" + string(r) + ")"
}

// 러너는 CR도 줄 끝으로 읽고, "::"는 줄 머리에서만 "##["는 줄 어디에서나 명령으로 읽는다.
var neutralize = strings.NewReplacer("\r\n", "\n", "\r", "\n", "##[", "## [")

// printQuoted는 대상 응답이 섞인 문구를 CI가 명령으로 읽지 않게 줄마다 "| "를 붙여 쓴다.
func printQuoted(w io.Writer, indent, text string) {
	if text = strings.TrimRight(neutralize.Replace(text), "\n"); text == "" {
		return
	}
	for _, line := range strings.Split(text, "\n") {
		_, _ = fmt.Fprintf(w, "%s| %s\n", indent, line)
	}
}
