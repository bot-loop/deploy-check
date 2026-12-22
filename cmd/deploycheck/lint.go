package main

import (
	"context"
	"flag"
	"fmt"
	"io"

	"github.com/bot-loop/deploy-check/suite"
)

func lintCommand(_ context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("deploycheck lint", flag.ContinueOnError)
	fs.SetOutput(stderr)
	root := fs.String("root", "expect", "directory holding one directory per service")
	if err := fs.Parse(args); err != nil {
		return exitUsage
	}
	if fs.NArg() > 0 {
		_, _ = fmt.Fprintf(stderr, "deploycheck: unexpected argument %q\n", fs.Arg(0))
		return exitUsage
	}
	suites, violations, err := suite.LintRoot(*root)
	for _, v := range violations {
		_, _ = fmt.Fprintln(stdout, v)
	}
	_, _ = fmt.Fprintf(stderr, "services: %d, violations: %d\n", suites, len(violations))
	switch {
	case err != nil:
		_, _ = fmt.Fprintf(stderr, "deploycheck: %v\n", err)
		return exitUsage
	// 검사한 서비스가 없으면 통과가 아니다.
	case suites == 0:
		_, _ = fmt.Fprintf(stderr, "deploycheck: no service directory in %q\n", *root)
		return exitUsage
	case len(violations) > 0:
		return exitFail
	}
	return exitPass
}
