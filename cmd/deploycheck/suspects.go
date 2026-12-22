package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/bot-loop/bot-record/record"
	"github.com/bot-loop/deploy-check/ghapi"
	"github.com/bot-loop/deploy-check/merged"
	"github.com/bot-loop/deploy-check/run"
	"github.com/bot-loop/deploy-check/runrecord"
	"github.com/bot-loop/deploy-check/suspects"
	"github.com/bot-loop/deploy-check/targets"
)

const suspectsFile = "suspects.json"

// githubClient는 환경 변수의 토큰과 API 주소로 읽기 클라이언트를 만든다.
func githubClient(getenv func(string) string) (*ghapi.Client, string, error) {
	token := getenv("GITHUB_TOKEN")
	if token == "" {
		return nil, "", errors.New("GITHUB_TOKEN is required")
	}
	apiURL := getenv("GITHUB_API_URL")
	if apiURL == "" {
		apiURL = "https://api.github.com"
	}
	api, err := ghapi.New(apiURL, token)
	return api, apiURL, err
}

func suspectsCommand(ctx context.Context, args []string, getenv func(string) string, stdout, stderr io.Writer) int {
	var q suspects.Query
	var cmd runrecord.Command
	fs := flag.NewFlagSet("deploycheck suspects", flag.ContinueOnError)
	fs.SetOutput(stderr)
	result := fs.String("result", "", "result.json of the failed check (required)")
	fs.StringVar(&q.Repository, "repo", "", "source repository, owner/name (required)")
	fs.StringVar(&q.From, "from", "", "last good ref, default: last pass in --spans")
	fs.StringVar(&q.To, "to", "", "deployed ref, default: target_version of the result")
	spans := fs.String("spans", "", "spans.jsonl with earlier passes (default <out>/spans.jsonl)")
	rules := fs.String("rules", "", "rules YAML file with suspect_paths")
	fs.StringVar(&cmd.BotVersion, "bot-version", "", "version of this bot (required)")
	fs.StringVar(&cmd.Trigger, "trigger", "", "human, schedule, interject or bot (required)")
	fs.StringVar(&cmd.DataScope, "data-scope", "", "data at the target, internal only (required)")
	out := fs.String("out", "out", "directory for suspects.json and spans.jsonl")
	if err := fs.Parse(args); err != nil {
		return exitUsage
	}
	fail := func(code int, err error) int {
		_, _ = fmt.Fprintf(stderr, "deploycheck: %s\n", neutralize.Replace(err.Error()))
		return code
	}
	if fs.NArg() > 0 {
		return fail(exitUsage, fmt.Errorf("unexpected argument %q", fs.Arg(0)))
	}
	// 이번 실행이 결과를 남기지 못해도 이전 결과가 읽히지 않게 먼저 지운다.
	if err := run.RemoveFile(*out, suspectsFile); err != nil {
		return fail(exitRecord, err)
	}
	if *result == "" || q.Repository == "" {
		return fail(exitUsage, errors.New("--result and --repo are required\n"+usage))
	}
	if err := runrecord.CheckCaller(cmd.BotVersion, cmd.Trigger, cmd.DataScope); err != nil {
		return fail(exitUsage, err)
	}
	res, err := failedResult(*result)
	if err != nil {
		return fail(exitUsage, err)
	}
	q.Service, q.TargetVersion = res.Service, res.TargetVersion
	for _, f := range res.Files {
		if f.Verdict == run.Fail {
			q.Failed = append(q.Failed, f.Name)
		}
	}
	to := q.To
	if to == "" {
		to = q.TargetVersion
	}
	errs := []error{merged.CheckRepo(q.Repository), merged.CheckRef(to)}
	if q.From != "" {
		errs = append(errs, merged.CheckRef(q.From))
	}
	if err := errors.Join(errs...); err != nil {
		return fail(exitUsage, err)
	}
	var ruleData []byte
	if *rules != "" {
		if q.Paths, ruleData, err = suspectPaths(*rules, q.Service); err != nil {
			return fail(exitUsage, err)
		}
	}
	cmd.RuleVersion = ruleVersion(ruleData)
	if *spans == "" {
		*spans = filepath.Join(*out, "spans.jsonl")
	}
	q.History = suspects.SpanFile(*spans)
	api, _, err := githubClient(getenv)
	if err != nil {
		return fail(exitUsage, err)
	}

	report, ferr := suspects.Find(ctx, api, q)
	printSuspects(stdout, stderr, report, ferr)
	if err := saveSuspects(*out, cmd, report); err != nil {
		return fail(exitRecord, err)
	}
	if report.Reason != "" {
		return exitUndecidable
	}
	return exitPass
}

// failedResult는 path의 result.json을 읽는다. 실패한 확인의 결과만 받는다.
func failedResult(path string) (run.Result, error) {
	var res run.Result
	data, err := os.ReadFile(path)
	if err != nil {
		return res, err
	}
	if err := json.Unmarshal(data, &res); err != nil {
		return res, fmt.Errorf("%s: %w", path, err)
	}
	if res.SchemaVersion != 1 || res.Service == "" || res.TargetVersion == "" {
		return res, fmt.Errorf("%s: result.json이 아님", path)
	}
	if res.Verdict != run.Fail {
		return res, fmt.Errorf("%s: 판정이 fail이 아님: %q", path, res.Verdict)
	}
	return res, nil
}

// suspectPaths는 규칙 파일에서 service의 suspect_paths와 파일 내용을 읽는다.
func suspectPaths(path, service string) (map[string][]string, []byte, error) {
	rules, err := targets.Load(path)
	if err != nil {
		return nil, nil, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, err
	}
	for _, repo := range rules.Repositories {
		for _, s := range repo.Services {
			if s.Service == service {
				return s.SuspectPaths, data, nil
			}
		}
	}
	return nil, nil, fmt.Errorf("%s: 서비스 %q가 없음", path, service)
}

// ruleVersion은 규칙 파일의 다이제스트다. 규칙 파일 없이 정렬하면 빈 내용의 값이다.
func ruleVersion(data []byte) string { return fmt.Sprintf("sha256:%x", sha256.Sum256(data)) }

// saveSuspects는 span을 남긴 실행만 suspects.json을 갖게 한다. span에는 로그인 이름과 PR 제목을 넣지 않는다.
func saveSuspects(dir string, cmd runrecord.Command, report suspects.Report) error {
	cmd.Kind, cmd.ExpectedSource = "suspects", "rule"
	cmd.Service, cmd.TargetVersion, cmd.Reason = report.Service, report.TargetVersion, report.Reason
	cmd.StartedAt, cmd.FinishedAt = report.StartedAt, report.FinishedAt
	var numbers []string
	for _, p := range report.PullRequests {
		numbers = append(numbers, "#"+strconv.Itoa(p.Number))
	}
	cmd.Extra = record.Span{"bot.deploy_check.suspect_count": len(numbers)}
	if len(numbers) > 0 {
		cmd.Extra["bot.deploy_check.suspect_prs"] = strings.Join(numbers, ",")
	}
	span, err := runrecord.CommandSpan(cmd)
	if err != nil {
		return err
	}
	pending, err := run.PrepareJSON(dir, suspectsFile, report)
	if err != nil {
		return err
	}
	if err := runrecord.Append(filepath.Join(dir, "spans.jsonl"), span); err != nil {
		return errors.Join(err, pending.Discard())
	}
	return pending.Commit()
}

// printSuspects의 파일 이름, 제목, 로그인 이름은 바깥에서 온 것이라 printQuoted로 쓴다.
func printSuspects(stdout, stderr io.Writer, report suspects.Report, err error) {
	_, _ = fmt.Fprintf(stdout, "suspects: %d pull requests, %d direct commits%s\n",
		len(report.PullRequests), report.DirectCommits, reasonSuffix(report.Reason))
	for _, p := range report.PullRequests {
		printQuoted(stdout, "  ", fmt.Sprintf("#%d %s [%s]", p.Number, p.Title, strings.Join(p.Overlap, ", ")))
	}
	for _, r := range report.Recipients {
		numbers := slices.Clone(r.PullRequests)
		slices.Sort(numbers)
		printQuoted(stdout, "  ", fmt.Sprintf("%s: %s %v", r.Role, r.Login, numbers))
	}
	for _, n := range report.Truncated {
		_, _ = fmt.Fprintf(stderr, "deploycheck: #%d의 파일 목록이 상한에 닿아 겹침 없음으로 처리함\n", n)
	}
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "deploycheck: suspects: %s\n", neutralize.Replace(err.Error()))
	}
}
