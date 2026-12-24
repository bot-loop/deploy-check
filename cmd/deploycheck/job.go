package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"time"

	"github.com/bot-loop/deploy-check/job"
	"github.com/bot-loop/deploy-check/run"
	"github.com/bot-loop/deploy-check/runid"
	"github.com/bot-loop/deploy-check/runrecord"
)

func jobCommand(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	var c job.Config
	fs := newFlagSet("deploycheck job", stderr)
	fs.StringVar(&c.Service, "service", "", "service name, the expectation directory in the image (required)")
	fs.StringVar(&c.TargetVersion, "version", "", "version deployed at the target (required)")
	fs.StringVar(&c.Image, "image", "", "image with deploycheck, hurl and expectations (required)")
	fs.StringVar(&c.Target, "target", "", "target URL seen from the cluster, http(s)://host[:port] (required)")
	fs.StringVar(&c.Probe.Path, "version-path", "", "path that reports the deployed version (required)")
	fs.StringVar(&c.Probe.Header, "version-header", "", "response header that carries the version (required)")
	fs.DurationVar(&c.Probe.Wait, "version-wait", 5*time.Minute, "limit for waiting for --version")
	fs.DurationVar(&c.Timeout, "timeout", 2*time.Minute, "limit for the hurl run")
	fs.StringVar(&c.Namespace, "namespace", "deploy-check", "namespace for the job")
	fs.StringVar(&c.BotVersion, "bot-version", "", "version of this bot (required)")
	fs.StringVar(&c.Trigger, "trigger", "", "human, schedule, interject or bot (required)")
	fs.StringVar(&c.DataScope, "data-scope", "", "data at the target, internal only (required)")
	contextName := fs.String("context", "", "kubeconfig context, required outside a cluster")
	kubeconfig := fs.String("kubeconfig", "", "kubeconfig file")
	out := fs.String("out", "out", "directory for result.json and spans.jsonl")
	parseErr := fs.Parse(args)
	if errors.Is(parseErr, flag.ErrHelp) {
		return exitUsage
	}
	fail := func(code int, err error) int {
		printError(stderr, err.Error())
		return code
	}
	// run처럼 인자를 보기 전에 지운다.
	if err := removeRunOutputs(flagValue(fs, args, "out")); err != nil {
		return fail(exitRecord, err)
	}
	if parseErr != nil {
		return exitUsage
	}
	if fs.NArg() > 0 {
		return fail(exitUsage, fmt.Errorf("unexpected argument %q", fs.Arg(0)))
	}
	if c.Service == "" || c.TargetVersion == "" || c.Image == "" || c.Target == "" {
		return fail(exitUsage, errors.New("--service, --version, --image and --target are required\n"+usage))
	}
	rec := runrecord.Run{BotVersion: c.BotVersion, Trigger: c.Trigger, DataScope: c.DataScope, TargetVersion: c.TargetVersion}
	if err := runrecord.Check(rec); err != nil {
		return fail(exitUsage, err)
	}
	c.Probe.Want = c.TargetVersion
	id, err := runid.New()
	if err != nil {
		return fail(exitRecord, err)
	}
	c.RunID = id
	// API를 부르기 전에 입력을 모두 거부한다.
	if _, err := job.Manifest(c); err != nil {
		return fail(exitUsage, err)
	}
	client, err := job.Connect(*kubeconfig, *contextName)
	if err != nil {
		return fail(exitUsage, err)
	}

	res, err := job.Runner{Client: client}.Run(ctx, c)
	if errors.Is(err, run.ErrInput) {
		return fail(exitUsage, err)
	}
	if err != nil {
		return fail(exitRecord, err)
	}
	printResult(stdout, res)
	if res.CleanupError != "" {
		printError(stderr, res.CleanupError)
	}
	rec.Result = res
	if err := save(*out, rec); err != nil {
		return fail(exitRecord, err)
	}
	return exitCode(res.Verdict)
}
