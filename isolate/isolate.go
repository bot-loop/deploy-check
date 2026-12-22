// Package isolate는 실행마다 만든 논리 DB 하나에 대상 프로그램을 묶어 기대값을 확인한다.
package isolate

import (
	"context"
	"errors"
	"fmt"
	"log"
	"path/filepath"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/bot-loop/deploy-check/run"
	"github.com/bot-loop/deploy-check/rundb"
	"github.com/bot-loop/deploy-check/runid"
)

// MaxTimeout은 Hurl 실행 상한의 최댓값이다. db-sweep의 나이 하한(1시간)보다 짧아야 한다.
const MaxTimeout = 30 * time.Minute

const (
	startWait = 30 * time.Second
	stopGrace = 5 * time.Second
	// dropLimit은 rundb.Drop의 3번 시도를 모두 담는다.
	dropLimit = 40 * time.Second
)

// Config는 격리 실행 한 번의 입력이다.
type Config struct {
	Run              run.Config // Target은 비움. 프로그램이 알린 주소를 씀
	AdminURL, RunURL string
	Template         string
	Program          string
	Args             []string
}

// Run은 실행용 DB를 만들고 프로그램을 띄워 기대값을 확인한 뒤 DB를 지운다.
// run.ErrInput으로 감싼 오류와 임시 폴더를 만들지 못한 오류만 돌려주고, 나머지 실패는 Result에 담는다.
func Run(ctx context.Context, c Config) (res run.Result, err error) {
	var admin *rundb.Admin
	defer func() {
		if admin == nil {
			return
		}
		if err := admin.Close(context.WithoutCancel(ctx)); err != nil {
			log.Print(err)
		}
	}()
	r := runner{
		create: func(ctx context.Context, id runid.ID) (rundb.Name, error) {
			opened, err := rundb.Open(ctx, c.AdminURL)
			if err != nil {
				return "", err
			}
			admin = opened
			return admin.Create(ctx, c.Template, id)
		},
		drop: func(ctx context.Context, n rundb.Name) error {
			return admin.Drop(ctx, n)
		},
		startWait: startWait,
		stopGrace: stopGrace,
	}
	return r.run(ctx, c)
}

// runner의 DB 생성과 삭제는 테스트에서 바꿔 끼운다.
type runner struct {
	create               func(context.Context, runid.ID) (rundb.Name, error)
	drop                 func(context.Context, rundb.Name) error
	startWait, stopGrace time.Duration
}

// check는 DB에 접속하기 전에 입력을 검사한다.
func check(c Config) error {
	input := func(format string, args ...any) error {
		return fmt.Errorf("%w: "+format, append([]any{run.ErrInput}, args...)...)
	}
	if c.AdminURL == "" || c.RunURL == "" {
		return input("관리 접속 URL과 실행 접속 URL이 모두 필요함")
	}
	// 파싱 오류 원문에는 접속 정보가 있을 수 있어 싣지 않는다.
	admin, err := pgx.ParseConfig(c.AdminURL)
	if err != nil {
		return input("관리 접속 URL을 해석하지 못함")
	}
	if _, err := rundb.RunURL(c.RunURL, ""); err != nil {
		return input("%w", err)
	}
	runner, err := pgx.ParseConfig(c.RunURL)
	if err != nil {
		return input("실행 접속 URL을 해석하지 못함")
	}
	if admin.User == runner.User {
		return input("관리 계정과 실행 계정이 같음")
	}
	if err := rundb.CheckTemplate(c.Template); err != nil {
		return input("%w", err)
	}
	if c.Program == "" {
		return input("실행할 프로그램이 없음")
	}
	if c.Run.Target != "" {
		return input("target은 프로그램이 알린 주소를 씀")
	}
	if c.Run.Timeout <= 0 || c.Run.Timeout > MaxTimeout {
		return input("timeout은 0보다 크고 %s 이하여야 함", MaxTimeout)
	}
	return nil
}

func (r runner) run(ctx context.Context, c Config) (res run.Result, err error) {
	if err := check(c); err != nil {
		return run.Result{}, err
	}
	expect, err := run.LoadSuite(c.Run.Suite)
	if err != nil {
		return run.Result{}, err
	}
	dir, err := filepath.Abs(c.Run.Suite)
	if err != nil {
		return run.Result{}, err
	}
	id := c.Run.RunID
	if id == "" {
		if id, err = runid.New(); err != nil {
			return run.Result{}, err
		}
	}
	res = run.NewResult(dir, expect)
	res.RunID = id
	started := res.StartedAt
	defer func() {
		res.StartedAt, res.FinishedAt = started, time.Now().UTC()
	}()
	undecidable := func(reason run.Reason, err error) (run.Result, error) {
		res.Verdict, res.Reason, res.Detail = run.Undecidable, reason, err.Error()
		if ctx.Err() != nil {
			res.Reason = run.Cancelled
		}
		return res, nil
	}

	name, err := r.create(ctx, id)
	if err != nil {
		return undecidable(run.DBCreate, err)
	}
	// 확인 결과나 취소와 무관하게 지운다. 삭제 실패는 대상에 대한 판정을 바꾸지 않는다.
	defer func() {
		dropCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), dropLimit)
		defer cancel()
		if dropErr := r.drop(dropCtx, name); dropErr != nil {
			res.CleanupError = fmt.Sprintf("DB %s 삭제 실패: %v", name, dropErr)
			if err != nil {
				err = errors.Join(err, errors.New(res.CleanupError))
			}
		}
	}()

	url, err := rundb.RunURL(c.RunURL, name)
	if err != nil {
		return undecidable(run.TargetStart, err)
	}
	p, err := start(c.Program, c.Args, url)
	if err != nil {
		return undecidable(run.TargetStart, err)
	}
	// defer는 거꾸로 실행되므로 프로그램을 먼저 끝내고 DB를 지운다.
	defer p.stop(r.stopGrace)
	addr, err := p.address(ctx, r.startWait)
	if err != nil {
		return undecidable(run.TargetStart, err)
	}

	config := c.Run
	config.Target, config.RunID = "http://"+addr, id
	res, err = run.Run(ctx, config)
	if err != nil {
		return res, err
	}
	// 실행 도중에 죽은 대상의 통과는 믿지 않는다.
	if res.Verdict == run.Pass && p.ended() {
		res.Verdict, res.Reason, res.Detail = run.Undecidable, run.TargetExit, "확인이 끝나기 전에 프로그램이 끝남"
	}
	return res, nil
}
