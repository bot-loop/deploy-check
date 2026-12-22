package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"time"

	"github.com/bot-loop/deploy-check/rundb"
)

func dbSweepCommand(ctx context.Context, args []string, getenv func(string) string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("deploycheck db-sweep", flag.ContinueOnError)
	fs.SetOutput(stderr)
	olderThan := fs.Duration("older-than", time.Hour, "drop run databases older than this, at least 1h")
	dryRun := fs.Bool("dry-run", false, "list what would be dropped")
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
	if *olderThan < time.Hour {
		return fail(exitUsage, errors.New("--older-than must be at least 1h"))
	}
	adminURL := getenv(adminURLEnv)
	if adminURL == "" {
		return fail(exitUsage, fmt.Errorf("%s is required", adminURLEnv))
	}
	admin, err := rundb.Open(ctx, adminURL)
	if err != nil {
		return fail(exitRecord, err)
	}
	swept, err := admin.Sweep(ctx, *olderThan, *dryRun)
	inUse := 0
	for _, s := range swept {
		_, _ = fmt.Fprintf(stdout, "%s %s\n", s.Name, s.Outcome)
		if s.Outcome == rundb.InUse {
			inUse++
		}
	}
	_, _ = fmt.Fprintf(stdout, "databases: %d, in_use: %d\n", len(swept), inUse)
	if err := errors.Join(err, admin.Close(context.WithoutCancel(ctx))); err != nil {
		return fail(exitRecord, err)
	}
	return exitPass
}
