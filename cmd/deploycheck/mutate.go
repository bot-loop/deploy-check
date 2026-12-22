package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/bot-loop/deploy-check/mutate"
	"github.com/bot-loop/deploy-check/run"
)

func mutateCommand(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	return measureCommand(ctx, args, stdout, stderr, run.Run)
}

func measureCommand(ctx context.Context, args []string, stdout, stderr io.Writer, r mutate.Runner) int {
	fs := flag.NewFlagSet("deploycheck mutate", flag.ContinueOnError)
	fs.SetOutput(stderr)
	suite := fs.String("suite", "", "expectation directory for the demo service (required)")
	out := fs.String("out", "", "measurement document to write (required)")
	note := fs.String("note", "", "state of the expectations, written into the document (required)")
	hurl := fs.String("hurl", "hurl", "hurl executable")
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
	if *suite == "" || *out == "" || strings.TrimSpace(*note) == "" {
		return fail(exitUsage, errors.New("--suite, --out and --note are required\n"+usage))
	}

	report, err := mutate.Measure(ctx, *suite, *hurl, r)
	switch {
	case errors.Is(err, run.ErrInput):
		return fail(exitUsage, err)
	case errors.Is(err, mutate.ErrBaseline):
		return fail(exitUndecidable, err)
	case err != nil:
		return fail(exitRecord, err)
	}
	if err := os.MkdirAll(filepath.Dir(*out), 0o750); err != nil {
		return fail(exitRecord, err)
	}
	// 저장소에 올리는 문서라 다른 파일과 같은 권한을 쓴다.
	if err := os.WriteFile(*out, []byte(report.Markdown(*note)), 0o644); err != nil { //nolint:gosec // G306
		return fail(exitRecord, err)
	}

	missed, decided := report.FalsePass()
	undecidable := len(report.Rows) - decided
	_, _ = fmt.Fprintf(stdout, "missed: %d, decided: %d, undecidable: %d\n", missed, decided, undecidable)
	switch {
	case undecidable > 0:
		return exitUndecidable
	case missed > 0:
		return exitFail
	}
	return exitPass
}
