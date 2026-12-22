//go:build integration

package rundb_test

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/bot-loop/deploy-check/internal/pgtest"
	"github.com/bot-loop/deploy-check/rundb"
	"github.com/bot-loop/deploy-check/runid"
)

var server *pgtest.Server

func TestMain(m *testing.M) {
	var err error
	if server, err = pgtest.Start(context.Background()); err != nil {
		log.Fatal(err)
	}
	code := m.Run()
	if err := server.Close(); err != nil {
		log.Print(err)
		code = 1
	}
	os.Exit(code)
}

// oldName은 이름의 시각이 정리 기준보다 오래된 실행 DB 이름이다.
func oldName(i int) rundb.Name {
	return rundb.NewName(time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC), runid.ID(fmt.Sprintf("%016x", i)))
}

func open(t *testing.T) *rundb.Admin {
	t.Helper()
	a, err := rundb.Open(context.Background(), server.AdminURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := a.Close(context.Background()); err != nil {
			t.Error(err)
		}
	})
	return a
}

func exec(t *testing.T, url string, statements ...string) {
	t.Helper()
	if err := pgtest.Exec(context.Background(), url, statements...); err != nil {
		t.Fatal(err)
	}
}

// database는 문장으로 DB를 만들고 테스트 뒤에 지운다.
func database(t *testing.T, name, options string) {
	t.Helper()
	id := pgx.Identifier{name}.Sanitize()
	exec(t, server.AdminURL, "CREATE DATABASE "+id+" "+options)
	t.Cleanup(func() {
		exec(t, server.SuperURL,
			"UPDATE pg_database SET datistemplate = false WHERE datname = '"+name+"'",
			"DROP DATABASE IF EXISTS "+id+" WITH (FORCE)")
	})
}

func exists(t *testing.T, name string) bool {
	t.Helper()
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, server.SuperURL)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := conn.Close(ctx); err != nil {
			t.Error(err)
		}
	}()
	var found bool
	if err := conn.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM pg_database WHERE datname = $1)", name).Scan(&found); err != nil {
		t.Fatal(err)
	}
	return found
}

// session은 실행 계정으로 n에 접속해 테스트가 끝날 때까지 둔다.
func session(t *testing.T, n rundb.Name) *pgx.Conn {
	t.Helper()
	url, err := rundb.RunURL(server.RunURL, n)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := pgx.Connect(context.Background(), url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close(context.Background()) }) // 서버가 끊은 접속일 수 있음
	return conn
}

func TestCreateAndDrop(t *testing.T) {
	a := open(t)
	ctx := context.Background()
	n, err := a.Create(ctx, pgtest.Template, runid.ID("00000000000000a1"))
	if err != nil {
		t.Fatal(err)
	}
	if age := time.Since(n.CreatedAt()); age < -time.Minute || age > time.Minute {
		t.Errorf("name %s: age %v", n, age)
	}
	if _, err := session(t, n).Exec(ctx, "INSERT INTO orders (item_id, quantity) VALUES (1, 1)"); err != nil {
		t.Errorf("run role cannot insert: %v", err)
	}
	if err := a.Drop(ctx, n); err != nil {
		t.Fatal(err)
	}
	if exists(t, string(n)) {
		t.Errorf("%s still exists", n)
	}
	if err := a.Drop(ctx, n); err != nil {
		t.Errorf("second drop: %v", err)
	}
}

func TestDropWithLiveSession(t *testing.T) {
	a := open(t)
	ctx := context.Background()
	n, err := a.Create(ctx, pgtest.Template, runid.ID("00000000000000a2"))
	if err != nil {
		t.Fatal(err)
	}
	conn := session(t, n)
	if err := a.Drop(ctx, n); err != nil {
		t.Fatal(err)
	}
	if err := conn.Ping(ctx); err == nil || exists(t, string(n)) {
		t.Errorf("ping = %v, exists = %v", err, exists(t, string(n)))
	}
}

// 취소된 질의는 pgx 접속을 닫는다. 그 뒤의 삭제는 다시 접속해야 한다.
func TestDropAfterConnectionClosed(t *testing.T) {
	a := open(t)
	ctx := context.Background()
	n, err := a.Create(ctx, pgtest.Template, runid.ID("00000000000000a3"))
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Close(ctx); err != nil {
		t.Fatal(err)
	}
	if err := a.Drop(ctx, n); err != nil {
		t.Fatal(err)
	}
}

func TestCreateCancelled(t *testing.T) {
	a := open(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := a.Create(ctx, pgtest.Template, runid.ID("00000000000000a4")); !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v", err)
	}
}

func TestDropRejectsOtherNames(t *testing.T) {
	database(t, "keep_me", "")
	if err := open(t).Drop(context.Background(), "keep_me"); err == nil || !exists(t, "keep_me") {
		t.Errorf("Drop(keep_me) = %v, exists = %v", err, exists(t, "keep_me"))
	}
}

func TestSweepLeavesOtherDatabases(t *testing.T) {
	database(t, "dcrun_keep", "")
	database(t, "other_data", "")
	old := oldName(1)
	database(t, string(old), "")
	swept, err := open(t).Sweep(context.Background(), time.Hour, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(swept) != 1 || swept[0] != (rundb.Swept{Name: old, Outcome: rundb.Dropped}) {
		t.Errorf("swept = %v", swept)
	}
	if exists(t, string(old)) || !exists(t, "dcrun_keep") || !exists(t, "other_data") {
		t.Error("wrong databases after sweep")
	}
}

func TestSweepSkipsInUse(t *testing.T) {
	busy, idle := oldName(2), oldName(3)
	database(t, string(busy), "")
	database(t, string(idle), "")
	session(t, busy)
	swept, err := open(t).Sweep(context.Background(), time.Hour, false)
	if err != nil {
		t.Fatal(err)
	}
	want := []rundb.Swept{{Name: busy, Outcome: rundb.InUse}, {Name: idle, Outcome: rundb.Dropped}}
	if fmt.Sprint(swept) != fmt.Sprint(want) || !exists(t, string(busy)) {
		t.Errorf("swept = %v, want %v", swept, want)
	}
}

func TestSweepDryRun(t *testing.T) {
	old := oldName(4)
	database(t, string(old), "")
	swept, err := open(t).Sweep(context.Background(), time.Hour, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(swept) != 1 || swept[0].Outcome != rundb.WouldDrop || !exists(t, string(old)) {
		t.Errorf("swept = %v", swept)
	}
}

// 소유자가 아닌 DB는 지우지 못한다. 실패해도 나머지는 지운다.
func TestSweepContinuesAfterFailure(t *testing.T) {
	foreign, own := oldName(5), oldName(6)
	exec(t, server.SuperURL, "CREATE DATABASE "+string(foreign))
	t.Cleanup(func() { exec(t, server.SuperURL, "DROP DATABASE IF EXISTS "+string(foreign)) })
	database(t, string(own), "")
	swept, err := open(t).Sweep(context.Background(), time.Hour, false)
	if err == nil || !strings.Contains(err.Error(), "SQLSTATE 42501") {
		t.Errorf("err = %v", err)
	}
	want := []rundb.Swept{{Name: foreign, Outcome: rundb.Failed}, {Name: own, Outcome: rundb.Dropped}}
	if fmt.Sprint(swept) != fmt.Sprint(want) {
		t.Errorf("swept = %v, want %v", swept, want)
	}
}

func TestSweepKeepsRecent(t *testing.T) {
	a := open(t)
	ctx := context.Background()
	n, err := a.Create(ctx, pgtest.Template, runid.ID("00000000000000a5"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := a.Drop(ctx, n); err != nil {
			t.Error(err)
		}
	})
	if swept, err := a.Sweep(ctx, time.Hour, false); err != nil || len(swept) != 0 || !exists(t, string(n)) {
		t.Errorf("swept = %v, %v", swept, err)
	}
	if swept, err := a.Sweep(ctx, time.Hour-time.Second, false); err == nil || len(swept) != 0 {
		t.Errorf("short age: swept = %v, %v", swept, err)
	}
}

func TestCreateRejectsTemplateName(t *testing.T) {
	// 규칙 밖 이름이지만 템플릿 상태는 맞아, 이름 검사가 없으면 복제된다.
	database(t, "Bad-Template", "IS_TEMPLATE true ALLOW_CONNECTIONS false")
	n, err := open(t).Create(context.Background(), "Bad-Template", runid.ID("00000000000000a6"))
	if err == nil {
		t.Errorf("created %s", n)
	}
}

// 규칙 밖 id로 만든 DB는 Drop이 받지 않아 남는다.
func TestCreateRejectsRunID(t *testing.T) {
	if n, err := open(t).Create(context.Background(), pgtest.Template, runid.ID("x")); err == nil {
		t.Errorf("created %s", n)
	}
}

func TestCreateRejectsOpenTemplate(t *testing.T) {
	database(t, "open_template", "IS_TEMPLATE true ALLOW_CONNECTIONS true")
	database(t, "plain_database", "ALLOW_CONNECTIONS false")
	a := open(t)
	for _, template := range []string{"open_template", "plain_database", "missing_template"} {
		if n, err := a.Create(context.Background(), template, runid.ID("00000000000000a7")); err == nil {
			t.Errorf("%s: created %s", template, n)
		}
	}
}

func TestCreateRefusesTooManyLeftovers(t *testing.T) {
	for i := range 50 {
		database(t, string(oldName(100+i)), "")
	}
	n, err := open(t).Create(context.Background(), pgtest.Template, runid.ID("00000000000000a8"))
	if err == nil || !strings.Contains(err.Error(), "db-sweep") {
		t.Errorf("Create = %s, %v", n, err)
	}
}

func TestErrorHidesConnectionDetails(t *testing.T) {
	_, err := rundb.Open(context.Background(), strings.Replace(server.AdminURL, "dc_admin", "no_such_role", 1))
	if err == nil || err.Error() != "관리 접속 실패 (SQLSTATE 28000)" {
		t.Errorf("err = %v", err)
	}
}
