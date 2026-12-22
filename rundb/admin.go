package rundb

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/bot-loop/deploy-check/runid"
)

const (
	maxLeftovers  = 50
	minSweepAge   = time.Hour
	createTimeout = 30 * time.Second
	dropTimeout   = 10 * time.Second
	dropAttempts  = 3
	dropInterval  = time.Second

	objectInUse = "55006"
)

// Error의 문구에는 작업 이름과 SQLSTATE나 시간 초과만 있다. 접속 오류 원문에는 호스트와 계정이 들어간다.
type Error struct {
	Op  string
	Err error
}

func (e *Error) Error() string {
	var pg *pgconn.PgError
	if errors.As(e.Err, &pg) {
		return e.Op + " (SQLSTATE " + pg.Code + ")"
	}
	if errors.Is(e.Err, context.DeadlineExceeded) {
		return e.Op + " (시간 초과)"
	}
	return e.Op
}

func (e *Error) Unwrap() error { return e.Err }

// Admin은 관리 접속 하나다. 동시에 쓰지 않는다.
type Admin struct {
	config *pgx.ConnConfig
	conn   *pgx.Conn
}

// Open은 관리 계정으로 접속한다. 관리 계정은 CREATEDB가 있고 실행 계정의 구성원이어야 한다.
func Open(ctx context.Context, adminURL string) (*Admin, error) {
	config, err := pgx.ParseConfig(adminURL)
	if err != nil {
		return nil, &Error{"관리 접속 URL 해석 실패", err}
	}
	a := &Admin{config: config}
	if err := a.connect(ctx); err != nil {
		return nil, err
	}
	return a, nil
}

// connect는 접속이 없거나 끊겼으면 다시 만든다. pgx는 취소된 질의의 접속을 닫는다.
func (a *Admin) connect(ctx context.Context) error {
	if a.conn != nil && !a.conn.IsClosed() {
		return nil
	}
	conn, err := pgx.ConnectConfig(ctx, a.config)
	if err != nil {
		return &Error{"관리 접속 실패", err}
	}
	a.conn = conn
	return nil
}

// Close는 관리 접속을 닫는다.
func (a *Admin) Close(ctx context.Context) error {
	if a.conn == nil || a.conn.IsClosed() {
		return nil
	}
	if err := a.conn.Close(ctx); err != nil {
		return &Error{"관리 접속 종료 실패", err}
	}
	return nil
}

// Create는 template을 복제해 새 DB를 만든다.
func (a *Admin) Create(ctx context.Context, template string, id runid.ID) (Name, error) {
	if err := CheckTemplate(template); err != nil {
		return "", err
	}
	if _, err := runid.Parse(string(id)); err != nil {
		return "", err
	}
	if err := a.connect(ctx); err != nil {
		return "", err
	}
	var isTemplate, allowConn bool
	err := a.conn.QueryRow(ctx, "SELECT datistemplate, datallowconn FROM pg_database WHERE datname = $1", template).
		Scan(&isTemplate, &allowConn)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", errors.New("템플릿 DB가 없음: " + template)
	}
	if err != nil {
		return "", &Error{"템플릿 확인 실패", err}
	}
	if !isTemplate || allowConn {
		return "", errors.New("템플릿은 IS_TEMPLATE true, ALLOW_CONNECTIONS false여야 함: " + template)
	}
	// 동시에 만들면 상한을 조금 넘을 수 있다. 정리 실패가 쌓여 디스크가 차는 것을 막는 값이다.
	var leftovers int
	if err := a.conn.QueryRow(ctx, "SELECT count(*) FROM pg_database WHERE datname ~ $1", namePattern).Scan(&leftovers); err != nil {
		return "", &Error{"남은 DB 확인 실패", err}
	}
	if leftovers >= maxLeftovers {
		return "", fmt.Errorf("남은 실행 DB가 %d개라 만들지 않음. db-sweep 필요", leftovers)
	}
	var now time.Time
	if err := a.conn.QueryRow(ctx, "SELECT now()").Scan(&now); err != nil {
		return "", &Error{"DB 시각 확인 실패", err}
	}
	name := NewName(now, id)
	if err := ctx.Err(); err != nil {
		return "", &Error{"DB 생성 취소", err}
	}
	// 생성 도중에 끊으면 DB가 생겼는지 알 수 없어 취소를 따르지 않는다.
	createCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), createTimeout)
	defer cancel()
	sql := "CREATE DATABASE " + pgx.Identifier{string(name)}.Sanitize() + " TEMPLATE " + pgx.Identifier{template}.Sanitize()
	if _, err := a.conn.Exec(createCtx, sql); err != nil {
		return "", &Error{"DB 생성 실패", err}
	}
	return name, nil
}

// Drop은 세션이 남아 있어도 n을 지운다.
func (a *Admin) Drop(ctx context.Context, n Name) error {
	if _, err := ParseName(string(n)); err != nil {
		return err
	}
	var err error
	for attempt := range dropAttempts {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return errors.Join(err, ctx.Err())
			case <-time.After(dropInterval):
			}
		}
		if err = a.drop(ctx, n, " WITH (FORCE)"); err == nil {
			return nil
		}
	}
	return err
}

func (a *Admin) drop(ctx context.Context, n Name, option string) error {
	ctx, cancel := context.WithTimeout(ctx, dropTimeout)
	defer cancel()
	if err := a.connect(ctx); err != nil {
		return err
	}
	if _, err := a.conn.Exec(ctx, "DROP DATABASE IF EXISTS "+pgx.Identifier{string(n)}.Sanitize()+option); err != nil {
		return &Error{"DB 삭제 실패 " + string(n), err}
	}
	return nil
}

// Swept의 Outcome 값.
const (
	Dropped   = "dropped"
	InUse     = "in_use"
	WouldDrop = "would_drop"
	Failed    = "failed"
)

// Swept는 정리 대상 하나의 결과다.
type Swept struct {
	Name    Name
	Outcome string // Dropped, InUse, WouldDrop, Failed
}

// Sweep은 olderThan보다 오래된 실행 DB를 지운다. 세션이 있는 DB는 남긴다.
// 삭제에 실패한 DB가 있어도 나머지를 계속 지우고 실패를 모아 돌려준다.
func (a *Admin) Sweep(ctx context.Context, olderThan time.Duration, dryRun bool) ([]Swept, error) {
	if olderThan < minSweepAge {
		return nil, fmt.Errorf("older-than은 %s 이상이어야 함", minSweepAge)
	}
	if err := a.connect(ctx); err != nil {
		return nil, err
	}
	var now time.Time
	if err := a.conn.QueryRow(ctx, "SELECT now()").Scan(&now); err != nil {
		return nil, &Error{"DB 시각 확인 실패", err}
	}
	rows, err := a.conn.Query(ctx, "SELECT datname FROM pg_database ORDER BY datname")
	if err != nil {
		return nil, &Error{"DB 목록 조회 실패", err}
	}
	databases, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, &Error{"DB 목록 조회 실패", err}
	}
	var swept []Swept
	var errs []error
	for _, database := range databases {
		name, err := ParseName(database)
		if err != nil || now.Sub(name.CreatedAt()) < olderThan {
			continue
		}
		outcome := WouldDrop
		if !dryRun {
			outcome = Dropped
			// FORCE를 쓰지 않아 실행 중인 DB는 55006으로 실패한다.
			if err := a.drop(ctx, name, ""); err != nil {
				var pg *pgconn.PgError
				if errors.As(err, &pg) && pg.Code == objectInUse {
					outcome = InUse
				} else {
					outcome = Failed
					errs = append(errs, err)
				}
			}
		}
		swept = append(swept, Swept{name, outcome})
	}
	return swept, errors.Join(errs...)
}
