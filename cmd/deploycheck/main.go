// deploycheck는 배포 확인 명령이다.
package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"
)

// 모든 하위 명령이 같은 종료 코드를 쓴다.
const (
	exitPass        = 0 // 통과
	exitFail        = 1 // 실패
	exitUsage       = 2 // 인자나 입력 파일 오류. 실행하지 않음
	exitUndecidable = 3 // 판정 불가
	exitRecord      = 4 // 결과나 기록을 저장하지 못함
)

const usage = `usage: deploycheck run --suite expect/<service> --target <url> --target-version <version>
                       --bot-version <version> --trigger <human|schedule|interject|bot> --data-scope internal
                       [--hurl hurl] [--out out] [--timeout 2m]
                       [--version-path <path> --version-header <name> [--version-wait 1m]] [--run-id <id>] [--result-line]
       deploycheck job --service <name> --version <version> --image <image> --target <url>
                       --version-path <path> --version-header <name> --bot-version <version>
                       --trigger <human|schedule|interject|bot> --data-scope internal [--version-wait 5m]
                       [--timeout 2m] [--namespace deploy-check] [--context <name>] [--kubeconfig <file>] [--out out]
       deploycheck handle --task <file> --event <file> --rules <file> --image <image>
                       [--namespace deploy-check] [--context <name>] [--kubeconfig <file>] [--out out]
       deploycheck isolated --suite expect/<service> --db-template <database> --target-version <version>
                       --bot-version <version> --trigger <human|schedule|interject|bot> --data-scope internal
                       [--hurl hurl] [--out out] [--timeout 2m] -- <program> [args...]
       deploycheck compare --primary <url> --secondary <url> --candidate <url> --requests <file>
                       --target-version <version> --bot-version <version>
                       --trigger <human|schedule|interject|bot> --data-scope internal
                       [--repeat 3] [--timeout 5m] [--allow-writes] [--out out]
                       [--primary-log <file> --secondary-log <file> --candidate-log <file>
                       [--log-field event] [--log-settle 2s]]
       deploycheck suspects --result <result.json> --repo <owner/name> --bot-version <version>
                       --trigger <human|schedule|interject|bot> --data-scope internal
                       [--from <ref>] [--to <ref>] [--spans <out>/spans.jsonl] [--rules <file>] [--out out]
       deploycheck notes --repo <owner/name> --from <ref> --to <ref> --result <result.json>
                       --check-url <https url> --bot-version <version>
                       --trigger <human|schedule|interject|bot> --data-scope internal
                       [--rules <file>] [--out out]
       deploycheck summarize --notes <notes.json> --request-out <file>
       deploycheck summarize --notes <notes.json> --response <file> --bot-version <version>
                       --trigger <human|schedule|interject|bot> --data-scope internal [--out out]
       deploycheck report [--out out] [--require-compare]
       deploycheck db-sweep [--older-than 1h] [--dry-run]
       deploycheck lint [--root expect]
       deploycheck expect-guard --repo <owner/name> --pr <number> --head <sha> [--base HEAD] [--root expect] [--summary <file>]
       deploycheck mutate --suite expect/demo --out <file> --note <text> [--hurl hurl]`

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := dispatch(ctx, os.Args[1:], os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}

func dispatch(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if len(args) > 0 {
		switch args[0] {
		case "run":
			return runCommand(ctx, args[1:], stdout, stderr)
		case "job":
			return jobCommand(ctx, args[1:], stdout, stderr)
		case "handle":
			return handleCommand(ctx, args[1:], os.Getenv, stdout, stderr)
		case "isolated":
			return isolatedCommand(ctx, args[1:], os.Getenv, stdout, stderr)
		case "compare":
			return compareCommand(ctx, args[1:], stdout, stderr)
		case "suspects":
			return suspectsCommand(ctx, args[1:], os.Getenv, stdout, stderr)
		case "notes":
			return notesCommand(ctx, args[1:], os.Getenv, stdout, stderr)
		case "summarize":
			return summarizeCommand(ctx, args[1:], os.Getenv, stdout, stderr)
		case "report":
			return reportCommand(args[1:], stdout, stderr)
		case "db-sweep":
			return dbSweepCommand(ctx, args[1:], os.Getenv, stdout, stderr)
		case "lint":
			return lintCommand(ctx, args[1:], stdout, stderr)
		case "expect-guard":
			return guardCommand(ctx, args[1:], stdout, stderr)
		case "mutate":
			return mutateCommand(ctx, args[1:], stdout, stderr)
		}
	}
	_, _ = fmt.Fprintln(stderr, usage)
	return exitUsage
}
