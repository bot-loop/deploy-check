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
		printError(stderr, fmt.Sprintf("unexpected argument %q", fs.Arg(0)))
		return exitUsage
	}
	suites, violations, err := suite.LintRoot(*root)
	for _, v := range violations {
		_, _ = fmt.Fprintln(stdout, v)
	}
	_, _ = fmt.Fprintf(stderr, "services: %d, violations: %d\n", suites, len(violations))
	switch {
	case err != nil:
		printError(stderr, err.Error())
		return exitUsage
	// 검사한 서비스가 없으면 통과가 아니다.
	case suites == 0:
		printError(stderr, fmt.Sprintf("no service directory in %q", *root))
		return exitUsage
	case len(violations) > 0:
		return exitFail
	}
	return exitPass
}
