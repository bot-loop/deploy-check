package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/bot-loop/deploy-check/deployverify"
	"github.com/bot-loop/deploy-check/job"
	"github.com/bot-loop/deploy-check/run"
	"github.com/bot-loop/deploy-check/runrecord"
	"github.com/bot-loop/deploy-check/suspects"
	"github.com/bot-loop/deploy-check/targets"
)

// eventFile은 event_ref와 관계없이 기록해 둔 이벤트 파일을 읽는다.
type eventFile string

func (f eventFile) Load(context.Context, string) ([]byte, error) { return os.ReadFile(string(f)) }

// handleCommand는 기록해 둔 task.v1과 push 이벤트를 처리기로 재생한다. 네트워크 포트를 열지 않는다.
func handleCommand(ctx context.Context, args []string, getenv func(string) string, stdout, stderr io.Writer) int {
	var h deployverify.Handler
	fs := flag.NewFlagSet("deploycheck handle", flag.ContinueOnError)
	fs.SetOutput(stderr)
	taskPath := fs.String("task", "", "task.v1 JSON file (required)")
	event := fs.String("event", "", "push event JSON file (required)")
	rules := fs.String("rules", "", "rules YAML file (required)")
	fs.StringVar(&h.Image, "image", "", "image with deploycheck, hurl and expectations (required)")
	fs.StringVar(&h.Namespace, "namespace", "deploy-check", "namespace for the jobs")
	contextName := fs.String("context", "", "kubeconfig context, required outside a cluster")
	kubeconfig := fs.String("kubeconfig", "", "kubeconfig file")
	out := fs.String("out", "out", "directory for <service>/result.json and spans.jsonl")
	parseErr := fs.Parse(args)
	if errors.Is(parseErr, flag.ErrHelp) {
		return exitUsage
	}
	// 오류 문구에 설정 저장소의 값이 섞일 수 있어 CI가 명령으로 읽지 않게 쓴다.
	fail := func(code int, err error) int {
		_, _ = fmt.Fprintf(stderr, "deploycheck: %s\n", neutralize.Replace(err.Error()))
		return code
	}
	// 이번 실행이 결과를 남기지 못해도 이전 통과 결과가 읽히지 않게 인자를 보기 전에 지운다.
	loaded, rulesErr := targets.Load(flagValue(fs, args, "rules"))
	dirs, err := serviceDirs(flagValue(fs, args, "out"), loaded, rulesErr)
	if err != nil {
		return fail(exitRecord, err)
	}
	for _, dir := range dirs {
		if err := removeOutputs(dir, "result.json", suspectsFile); err != nil {
			return fail(exitRecord, err)
		}
	}
	if parseErr != nil {
		return exitUsage
	}
	if fs.NArg() > 0 {
		return fail(exitUsage, fmt.Errorf("unexpected argument %q", fs.Arg(0)))
	}
	if *taskPath == "" || *event == "" || *rules == "" || h.Image == "" {
		return fail(exitUsage, errors.New("--task, --event, --rules and --image are required\n"+usage))
	}
	if rulesErr != nil {
		return fail(exitUsage, rulesErr)
	}
	h.Rules = loaded
	ruleData, err := os.ReadFile(*rules)
	if err != nil {
		return fail(exitUsage, err)
	}
	data, err := os.ReadFile(*taskPath)
	if err != nil {
		return fail(exitUsage, err)
	}
	task, err := deployverify.ParseTask(data)
	if err != nil {
		return fail(exitUsage, err)
	}
	api, apiURL, err := githubClient(getenv)
	if err != nil {
		return fail(exitUsage, err)
	}
	client, err := job.Connect(*kubeconfig, *contextName)
	if err != nil {
		return fail(exitUsage, err)
	}
	h.Events = eventFile(*event)
	h.Files = deployverify.GitHubFiles{Client: api, APIURL: apiURL}
	h.Jobs = job.Runner{Client: client}
	h.GitHub, h.History = api, suspects.SpanDir(*out)

	outcome, herr := h.Handle(ctx, task)
	code := report(task, ruleVersion(ruleData), outcome, *out, stdout, stderr)
	if errors.Is(herr, run.ErrInput) {
		return fail(exitUsage, herr)
	}
	if herr != nil {
		return fail(exitUndecidable, herr)
	}
	return code
}

// report는 무시한 것과 결과를 출력하고 <out>/<service>/에 저장한다. 종료 코드는 저장 실패, 실패, 판정 불가, 통과 순이다.
func report(task deployverify.Task, rules string, o deployverify.Outcome, out string, stdout, stderr io.Writer) int {
	for _, i := range o.Ignored {
		who := "event"
		if i.Service != "" {
			who = i.Service
		}
		_, _ = fmt.Fprintf(stdout, "ignored: %s: %s\n", who, i.Reason)
	}
	saved, verdicts := true, map[run.Verdict]bool{}
	for _, res := range o.Results {
		_, _ = fmt.Fprintf(stdout, "service: %s\n", res.Service)
		printResult(stdout, res)
		if res.CleanupError != "" {
			_, _ = fmt.Fprintf(stderr, "deploycheck: %s\n", res.CleanupError)
		}
		verdicts[res.Verdict] = true
		err := save(filepath.Join(out, res.Service), runrecord.Run{
			BotVersion: task.BotVersion, Trigger: task.Trigger, DataScope: task.DataScope,
			TargetVersion: res.TargetVersion, Result: res,
		})
		if err != nil {
			saved = false
			_, _ = fmt.Fprintf(stderr, "deploycheck: %s: %v\n", res.Service, err)
		}
	}
	// 관련 PR 계산의 실패는 종료 코드를 바꾸지 않는다. 저장 실패만 바꾼다.
	for _, s := range o.Suspects {
		_, _ = fmt.Fprintf(stdout, "service: %s\n", s.Service)
		printSuspects(stdout, stderr, s.Report, s.Err)
		cmd := runrecord.Command{
			BotVersion: task.BotVersion, Trigger: task.Trigger, DataScope: task.DataScope, RuleVersion: rules,
		}
		if err := saveSuspects(filepath.Join(out, s.Service), cmd, s.Report); err != nil {
			saved = false
			_, _ = fmt.Fprintf(stderr, "deploycheck: %s: %v\n", s.Service, err)
		}
	}
	switch {
	case !saved:
		return exitRecord
	case verdicts[run.Fail]:
		return exitFail
	case verdicts[run.Undecidable]:
		return exitUndecidable
	}
	return exitPass
}
