package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/bot-loop/deploy-check/job"
	"github.com/bot-loop/deploy-check/run"
	"github.com/bot-loop/deploy-check/runid"
	"github.com/bot-loop/deploy-check/runrecord"
	"github.com/bot-loop/deploy-check/suite"
)

func runCommand(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	var c run.Config
	var rec runrecord.Run
	var probe run.Probe
	fs := newFlagSet("deploycheck run", stderr)
	fs.StringVar(&c.Suite, "suite", "", "expectation directory, expect/<service> (required)")
	fs.StringVar(&c.Target, "target", "", "target URL, http(s)://host[:port] (required)")
	fs.StringVar(&c.HurlPath, "hurl", "hurl", "hurl executable")
	fs.DurationVar(&c.Timeout, "timeout", 2*time.Minute, "limit for the whole run")
	out := fs.String("out", "out", "directory for result.json and spans.jsonl")
	fs.StringVar(&rec.TargetVersion, "target-version", "", "version deployed at the target (required)")
	fs.StringVar(&rec.BotVersion, "bot-version", "", "version of this bot (required)")
	fs.StringVar(&rec.Trigger, "trigger", "", "human, schedule, interject or bot (required)")
	fs.StringVar(&rec.DataScope, "data-scope", "", "data at the target, internal only (required)")
	fs.StringVar(&probe.Path, "version-path", "", "path that reports the deployed version")
	fs.StringVar(&probe.Header, "version-header", "", "response header that carries the version")
	fs.DurationVar(&probe.Wait, "version-wait", time.Minute, "limit for waiting for --target-version")
	id := fs.String("run-id", "", "run id, 16 lowercase hex digits")
	resultLine := fs.Bool("result-line", false, "print only the result as one JSON line")
	parseErr := fs.Parse(args)
	if errors.Is(parseErr, flag.ErrHelp) {
		return exitUsage
	}
	fail := func(code int, err error) int {
		printError(stderr, err.Error())
		return code
	}
	// 이번 실행이 결과를 남기지 못해도 이전 통과 결과가 읽히지 않게 인자를 보기 전에 지운다.
	if err := removeRunOutputs(flagValue(fs, args, "out")); err != nil {
		return fail(exitRecord, err)
	}
	if parseErr != nil {
		return exitUsage
	}
	if fs.NArg() > 0 {
		return fail(exitUsage, fmt.Errorf("unexpected argument %q", fs.Arg(0)))
	}
	if c.Suite == "" || c.Target == "" {
		return fail(exitUsage, errors.New("--suite and --target are required\n"+usage))
	}
	if err := runrecord.Check(rec); err != nil {
		return fail(exitUsage, err)
	}
	set := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { set[f.Name] = true })
	if set["version-path"] != set["version-header"] || (set["version-wait"] && !set["version-path"]) {
		return fail(exitUsage, errors.New("--version-path and --version-header must be given together"))
	}
	if set["version-path"] {
		probe.Want = rec.TargetVersion
		c.Probe = &probe
	}
	if set["run-id"] {
		parsed, err := runid.Parse(*id)
		if err != nil {
			return fail(exitUsage, err)
		}
		c.RunID = parsed
	}

	res, err := run.Run(ctx, c)
	if errors.Is(err, run.ErrInput) {
		return fail(exitUsage, err)
	}
	if err != nil {
		return fail(exitRecord, err)
	}
	res.TargetVersion = rec.TargetVersion
	if *resultLine {
		if err := printResultLine(stdout, res); err != nil {
			return fail(exitRecord, err)
		}
	} else {
		printResult(stdout, res)
	}
	rec.Result = res
	if err := save(*out, rec); err != nil {
		return fail(exitRecord, err)
	}
	return exitCode(res.Verdict)
}

func exitCode(v run.Verdict) int {
	switch v {
	case run.Pass:
		return exitPass
	case run.Fail:
		return exitFail
	default:
		return exitUndecidable
	}
}

const maxResultLine = 1 << 20

// printResultLine은 job 명령이 Pod 로그에서 읽는 한 줄을 쓴다. JSON 안의 줄바꿈은 이스케이프된다.
func printResultLine(w io.Writer, res run.Result) error {
	data, err := json.Marshal(res)
	if err != nil {
		return err
	}
	line := job.ResultPrefix + string(data) + "\n"
	if len(line) > maxResultLine {
		return fmt.Errorf("결과 줄이 %d바이트를 넘음", maxResultLine)
	}
	_, err = io.WriteString(w, line)
	return err
}

// save는 span을 남긴 실행만 result.json을 갖게 한다.
func save(dir string, rec runrecord.Run) error {
	span, err := runrecord.Span(rec)
	if err != nil {
		return err
	}
	pending, err := run.PrepareResult(dir, rec.Result)
	if err != nil {
		return err
	}
	if err := runrecord.Append(filepath.Join(dir, "spans.jsonl"), span); err != nil {
		return errors.Join(err, pending.Discard())
	}
	return pending.Commit()
}

// printResult는 Pod 로그에서 읽은 결과도 쓴다. 그 파일 이름, 판정, 이유는 이 프로세스가 검사하지 않은 값이다.
func printResult(w io.Writer, res run.Result) {
	_, _ = fmt.Fprintf(w, "verdict: %s%s\n", res.Verdict, reasonSuffix(res.Reason))
	printQuoted(w, "  ", res.Detail)
	for _, f := range res.Files {
		_, _ = fmt.Fprintf(w, "%s: %s%s (requests %d, asserts %d)\n",
			neutralize(suite.QuotePath(f.Name)), neutralize(string(f.Verdict)), reasonSuffix(f.Reason), f.Requests, f.Asserts)
		for _, failure := range f.Failures {
			_, _ = fmt.Fprintf(w, "  request %d, line %d\n", failure.Request, failure.Line)
			printQuoted(w, "    ", failure.Message)
		}
	}
}

// reasonSuffix의 이유는 Pod 로그나 result.json에서 읽은 값일 수 있어 neutralize를 거친다.
func reasonSuffix(r run.Reason) string {
	if r == "" {
		return ""
	}
	return " (" + neutralize(string(r)) + ")"
}

// 러너는 CR도 줄 끝으로 읽고, "##["는 줄 어디에서나, "::"는 앞 공백을 뗀 줄 머리에서만 명령으로 읽는다.
var (
	commandMarks = strings.NewReplacer("\r\n", "\n", "\r", "\n", "##[", "## [")
	lineCommand  = regexp.MustCompile(`(?m)^([\s\v\x{85}\p{Z}]*)::`)
)

// neutralize는 바깥에서 온 문구를 CI가 명령으로 읽지 않게 바꾼다. 줄 머리의 "::"는 ": :"가 된다.
func neutralize(text string) string {
	return lineCommand.ReplaceAllString(commandMarks.Replace(text), "$1: :")
}

// neutralWriter는 쓰기마다 neutralize를 거친다. flag 패키지가 오류 하나를 한 번에 쓰므로 나뉜 문구는 잇지 않는다.
type neutralWriter struct{ w io.Writer }

func (n neutralWriter) Write(p []byte) (int, error) {
	if _, err := io.WriteString(n.w, neutralize(string(p))); err != nil {
		return 0, err
	}
	return len(p), nil
}

// newFlagSet은 하위 명령의 플래그를 만든다. 해석 오류에 인자가 그대로 들어가 neutralWriter로 쓴다.
func newFlagSet(name string, stderr io.Writer) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(neutralWriter{stderr})
	return fs
}

// printError는 오류 문구에 PR, 설정 저장소, 대상, 클러스터에서 온 값이 섞일 수 있어 neutralize를 거쳐 쓴다.
func printError(w io.Writer, text string) {
	_, _ = fmt.Fprintf(w, "deploycheck: %s\n", neutralize(text))
}

// printQuoted는 대상 응답이 섞인 문구를 CI가 명령으로 읽지 않게 줄마다 "| "를 붙여 쓴다.
func printQuoted(w io.Writer, indent, text string) {
	if text = strings.TrimRight(commandMarks.Replace(text), "\n"); text == "" {
		return
	}
	for _, line := range strings.Split(text, "\n") {
		_, _ = fmt.Fprintf(w, "%s| %s\n", indent, line)
	}
}
