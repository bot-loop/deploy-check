//go:build integration

// Package pgtest는 통합 테스트용 Postgres 컨테이너를 띄우고 README의 역할과 템플릿을 준비한다.
package pgtest

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/bot-loop/deploy-check/demo/pgstore"
)

// Template은 준비한 템플릿 DB의 이름이다.
const Template = "demo_template"

const image = "postgres:18.7@sha256:5bf055c7e002b432aea71501b03b09c53097f68e4456a87529efb48637fae579"

// Server는 띄운 컨테이너 하나다. 127.0.0.1에만 열려 있고 비밀번호 없이 접속한다.
type Server struct {
	SuperURL, AdminURL, RunURL string
	container                  string
}

// Start는 Docker가 없으면 실패한다. DEPLOYCHECK_PG_IMAGE로 이미지를 바꿀 수 있다.
func Start(ctx context.Context) (_ *Server, err error) {
	ref := os.Getenv("DEPLOYCHECK_PG_IMAGE")
	if ref == "" {
		ref = image
	}
	// 버릴 데이터라 fsync를 끈다. DB 생성과 삭제가 빨라진다.
	id, err := docker(ctx, "run", "-d", "--rm", "-p", "127.0.0.1::5432", "-e", "POSTGRES_HOST_AUTH_METHOD=trust", ref, "-c", "fsync=off")
	if err != nil {
		return nil, err
	}
	s := &Server{container: id}
	defer func() {
		if err != nil {
			err = errors.Join(err, s.Close())
		}
	}()
	addr, err := docker(ctx, "port", id, "5432/tcp")
	if err != nil {
		return nil, err
	}
	url := func(user string) string { return "postgres://" + user + "@" + addr + "/postgres?sslmode=disable" }
	s.SuperURL, s.AdminURL, s.RunURL = url("postgres"), url("dc_admin"), url("dc_run")

	// 초기화 중의 임시 서버는 TCP를 열지 않으므로 접속되면 준비가 끝난 것이다.
	waitCtx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	for {
		conn, connErr := pgx.Connect(waitCtx, s.SuperURL)
		if connErr == nil {
			if err := conn.Close(waitCtx); err != nil {
				return nil, err
			}
			break
		}
		select {
		case <-waitCtx.Done():
			return nil, fmt.Errorf("postgres not ready: %w", connErr)
		case <-time.After(200 * time.Millisecond):
		}
	}

	if err := Exec(ctx, s.SuperURL,
		"CREATE ROLE dc_run LOGIN",
		"CREATE ROLE dc_admin LOGIN CREATEDB IN ROLE dc_run",
		"CREATE DATABASE "+Template); err != nil {
		return nil, err
	}
	template := strings.Replace(s.SuperURL, "/postgres?", "/"+Template+"?", 1)
	if err := Exec(ctx, template, pgstore.Schema, "GRANT SELECT, INSERT ON orders TO dc_run"); err != nil {
		return nil, err
	}
	if err := Exec(ctx, s.SuperURL, "ALTER DATABASE "+Template+" WITH IS_TEMPLATE true ALLOW_CONNECTIONS false"); err != nil {
		return nil, err
	}
	return s, nil
}

// Close는 컨테이너와 그 볼륨을 지운다.
func (s *Server) Close() error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	_, err := docker(ctx, "rm", "-f", "-v", s.container)
	return err
}

// Exec는 url에 접속해 문장을 차례로 실행한다.
func Exec(ctx context.Context, url string, statements ...string) (err error) {
	conn, err := pgx.Connect(ctx, url)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, conn.Close(ctx)) }()
	for _, sql := range statements {
		if _, err := conn.Exec(ctx, sql); err != nil {
			return fmt.Errorf("%s: %w", sql, err)
		}
	}
	return nil
}

func docker(ctx context.Context, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "docker", args...)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("docker %s: %w: %s", args[0], err, stderr.String())
	}
	return strings.TrimSpace(string(out)), nil
}
