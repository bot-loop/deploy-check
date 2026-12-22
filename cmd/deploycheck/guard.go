package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"regexp"

	"github.com/bot-loop/deploy-check/guard"
)

var (
	repoName  = regexp.MustCompile(`^[A-Za-z0-9-]+/[A-Za-z0-9_.-]+$`)
	commitSHA = regexp.MustCompile(`^[0-9a-f]{40}$`)
)

// guardCommand는 현재 폴더의 git 저장소에서 expect-guard를 실행한다.
func guardCommand(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("deploycheck expect-guard", flag.ContinueOnError)
	fs.SetOutput(stderr)
	repo := fs.String("repo", "", "owner/repository (required)")
	number := fs.Int("pr", 0, "pull request number (required)")
	head := fs.String("head", "", "head commit SHA to check (required)")
	base := fs.String("base", "HEAD", "base revision")
	root := fs.String("root", "expect", "protected directory")
	summary := fs.String("summary", "", "file to append the Markdown summary to")
	if err := fs.Parse(args); err != nil {
		return exitUsage
	}
	// 오류 문구에 PR이 정한 경로가 섞일 수 있어 CI가 명령으로 읽지 않게 쓴다.
	fail := func(code int, err error) int {
		_, _ = fmt.Fprintf(stderr, "deploycheck: %s\n", neutralize.Replace(err.Error()))
		return code
	}
	if fs.NArg() > 0 {
		return fail(exitUsage, fmt.Errorf("unexpected argument %q", fs.Arg(0)))
	}
	if !repoName.MatchString(*repo) || *number <= 0 || !commitSHA.MatchString(*head) {
		return fail(exitUsage, errors.New("--repo, --pr and --head (40 hex) are required\n"+usage))
	}
	token := os.Getenv("GITHUB_TOKEN")
	if token == "" {
		return fail(exitUsage, errors.New("GITHUB_TOKEN is required"))
	}
	apiURL := os.Getenv("GITHUB_API_URL")
	if apiURL == "" {
		apiURL = "https://api.github.com"
	}
	client, err := guard.NewClient(apiURL, *repo, token)
	if err != nil {
		return fail(exitUsage, err)
	}

	changes, err := guard.ChangedFiles(ctx, ".", *base, *head, *root)
	if err != nil {
		return fail(exitUndecidable, err)
	}
	if len(changes) == 0 {
		_, _ = fmt.Fprintf(stdout, "%q 변경 없음\n", *root)
		return exitPass
	}

	weakenings := guard.FindWeakenings(changes)
	for _, c := range changes {
		_, _ = fmt.Fprintf(stdout, "changed: %s\n", neutralize.Replace(fmt.Sprintf("%q", c.Path)))
	}
	for _, w := range weakenings {
		line := fmt.Sprintf("weakened: %s %q:%d before=%q after=%q", w.Kind, w.Path, w.Line, w.Before, w.After)
		_, _ = fmt.Fprintln(stdout, neutralize.Replace(line))
	}
	approver, approvalErr := guard.CheckApproval(ctx, client, *number, *head)
	if *summary != "" {
		if err := appendFile(*summary, guard.Summary(changes, weakenings, approver, approvalErr)); err != nil {
			return fail(exitRecord, err)
		}
	}
	switch {
	case errors.Is(approvalErr, guard.ErrNotApproved):
		return fail(exitFail, fmt.Errorf("%w\n라벨 %q를 떼고 다시 달 것", approvalErr, guard.ApprovalLabel))
	case approvalErr != nil:
		return fail(exitUndecidable, approvalErr)
	}
	_, _ = fmt.Fprintf(stdout, "approved by %q\n", approver)
	return exitPass
}

func appendFile(name, content string) (err error) {
	f, err := os.OpenFile(name, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	_, err = f.WriteString(content)
	return err
}
