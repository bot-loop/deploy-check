package rundb

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/bot-loop/deploy-check/runid"
)

func TestName(t *testing.T) {
	at := time.Date(2026, 12, 22, 18, 30, 0, 0, time.FixedZone("KST", 9*3600))
	n := NewName(at, runid.ID("0123456789abcdef"))
	if n != "dcrun_20261222093000_0123456789abcdef" {
		t.Fatalf("name = %s", n)
	}
	got, err := ParseName(string(n))
	if err != nil || got != n || !got.CreatedAt().Equal(at) {
		t.Errorf("ParseName = %s, %v, created %v", got, err, got.CreatedAt())
	}
	if !Name("postgres").CreatedAt().IsZero() {
		t.Error("CreatedAt of a foreign name is not zero")
	}
}

func TestParseNameRejects(t *testing.T) {
	const valid = "dcrun_20261222093000_0123456789abcdef"
	for _, s := range []string{
		"", "postgres", "demo_template", "dcrun_keep",
		strings.ToUpper(valid), valid + "x", "x" + valid, valid + "\n", valid + `"; DROP DATABASE x`,
		"dcrun_20261322093000_0123456789abcdef", "dcrun_2026122209300_0123456789abcdef",
		"dcrun_20261222093000_0123456789abcde",
	} {
		if _, err := ParseName(s); err == nil {
			t.Errorf("ParseName(%q) accepted", s)
		}
	}
}

func TestCheckTemplate(t *testing.T) {
	for _, s := range []string{"demo_template", "a", "a" + strings.Repeat("0", 62)} {
		if err := CheckTemplate(s); err != nil {
			t.Error(err)
		}
	}
	for _, s := range []string{"", "Demo", "1a", "_a", "a-b", `a"b`, "a b", "a" + strings.Repeat("0", 63)} {
		if err := CheckTemplate(s); err == nil {
			t.Errorf("CheckTemplate(%q) accepted", s)
		}
	}
}

func TestRunURL(t *testing.T) {
	const n = Name("dcrun_20261222093000_0123456789abcdef")
	for _, raw := range []string{
		"postgres://dc_run:pw@db.example:5433/postgres?sslmode=require",
		"postgresql://dc_run:pw@db.example:5433?sslmode=require",
		"postgres://dc_run:pw@db.example:5433/a?dbname=shared&database=shared&sslmode=require",
	} {
		got, err := RunURL(raw, n)
		if err != nil {
			t.Fatal(err)
		}
		c, err := pgx.ParseConfig(got)
		if err != nil {
			t.Fatal(err)
		}
		if c.Database != string(n) || c.User != "dc_run" || c.Password != "pw" || c.Host != "db.example" || c.Port != 5433 {
			t.Errorf("RunURL(%q): database %q, user %q, host %s:%d", raw, c.Database, c.User, c.Host, c.Port)
		}
		if u, err := url.Parse(got); err != nil || u.Query().Get("sslmode") != "require" {
			t.Errorf("RunURL(%q) lost sslmode", raw)
		}
	}
	for _, raw := range []string{"", "host=db user=dc_run password=pw", "http://dc_run:pw@db/x", "postgres://dc_run:pw@[::1"} {
		if _, err := RunURL(raw, n); err == nil || strings.Contains(err.Error(), "pw") {
			t.Errorf("RunURL(%q) = %v, want an error without the input", raw, err)
		}
	}
}

func TestErrorText(t *testing.T) {
	for want, cause := range map[string]error{
		"DB 생성 실패 (SQLSTATE 42501)": &pgconn.PgError{Code: "42501", Message: "host=db.example"},
		"DB 생성 실패 (시간 초과)":          context.DeadlineExceeded,
		"DB 생성 실패":                  errors.New("host=db.example"),
	} {
		if got := (&Error{"DB 생성 실패", cause}).Error(); got != want {
			t.Errorf("Error() = %q, want %q", got, want)
		}
	}
}
