package main

import (
	"errors"
	"flag"
	"fmt"
	"io"

	deployreport "github.com/bot-loop/deploy-check/report"
	"github.com/bot-loop/deploy-check/run"
)

const reportFile = "report.json"

// reportCommand는 --out의 결과 파일을 report.json으로 모은다. 확인을 실행하지 않아 span을 남기지 않는다.
func reportCommand(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("deploycheck report", flag.ContinueOnError)
	fs.SetOutput(stderr)
	out := fs.String("out", "out", "directory with result.json and the other outputs")
	requireCompare := fs.Bool("require-compare", false, "a pass without compare.json is undecidable")
	parseErr := fs.Parse(args)
	if errors.Is(parseErr, flag.ErrHelp) {
		return exitUsage
	}
	fail := func(code int, err error) int {
		_, _ = fmt.Fprintf(stderr, "deploycheck: %s\n", neutralize.Replace(err.Error()))
		return code
	}
	// 이번 실행이 보고를 남기지 못해도 이전 보고가 읽히지 않게 인자를 보기 전에 지운다.
	if err := removeOutputs(flagValue(fs, args, "out"), reportFile); err != nil {
		return fail(exitRecord, err)
	}
	if parseErr != nil {
		return exitUsage
	}
	if fs.NArg() > 0 {
		return fail(exitUsage, fmt.Errorf("unexpected argument %q", fs.Arg(0)))
	}
	r, err := deployreport.Build(*out, *requireCompare)
	if err != nil {
		return fail(exitUsage, fmt.Errorf("report: %w", err))
	}
	pending, err := run.PrepareJSON(*out, reportFile, r)
	if err != nil {
		return fail(exitRecord, err)
	}
	if err := pending.Commit(); err != nil {
		return fail(exitRecord, err)
	}
	_, _ = fmt.Fprintf(stdout, "report: %s%s\n", r.Verdict, reasonSuffix(r.Reason))
	return exitCode(r.Verdict)
}
