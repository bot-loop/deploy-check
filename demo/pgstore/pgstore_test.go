//go:build integration

package pgstore_test

import (
	"context"
	"log"
	"os"
	"slices"
	"testing"

	"github.com/bot-loop/deploy-check/demo"
	"github.com/bot-loop/deploy-check/demo/pgstore"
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

// runStore는 실행 하나가 받는 DB를 만들고 그 DB의 저장소를 연다.
func runStore(t *testing.T) (*pgstore.Store, string) {
	t.Helper()
	ctx := context.Background()
	admin, err := rundb.Open(ctx, server.AdminURL)
	if err != nil {
		t.Fatal(err)
	}
	id, err := runid.New()
	if err != nil {
		t.Fatal(err)
	}
	name, err := admin.Create(ctx, pgtest.Template, id)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := admin.Drop(ctx, name); err != nil {
			t.Error(err)
		}
		if err := admin.Close(ctx); err != nil {
			t.Error(err)
		}
	})
	url, err := rundb.RunURL(server.RunURL, name)
	if err != nil {
		t.Fatal(err)
	}
	return openStore(t, url), url
}

func openStore(t *testing.T, url string) *pgstore.Store {
	t.Helper()
	s, err := pgstore.Open(context.Background(), url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	return s
}

func add(t *testing.T, s *pgstore.Store, o demo.Order) {
	t.Helper()
	if err := s.Add(context.Background(), o); err != nil {
		t.Fatal(err)
	}
}

func list(t *testing.T, s *pgstore.Store) []demo.Order {
	t.Helper()
	orders, err := s.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return orders
}

func TestStoreKeepsOrder(t *testing.T) {
	s, _ := runStore(t)
	want := []demo.Order{{ItemID: 3, Quantity: 1}, {ItemID: 1, Quantity: 2}}
	for _, o := range want {
		add(t, s, o)
	}
	if got := list(t, s); !slices.Equal(got, want) {
		t.Errorf("list = %v, want %v", got, want)
	}
}

func TestRunsDoNotShareData(t *testing.T) {
	first, _ := runStore(t)
	second, _ := runStore(t)
	add(t, first, demo.Order{ItemID: 1, Quantity: 1})
	add(t, second, demo.Order{ItemID: 2, Quantity: 2})
	for s, want := range map[*pgstore.Store]demo.Order{first: {ItemID: 1, Quantity: 1}, second: {ItemID: 2, Quantity: 2}} {
		if got := list(t, s); !slices.Equal(got, []demo.Order{want}) {
			t.Errorf("list = %v, want only %v", got, want)
		}
	}
}

// 대조군. 두 저장소가 DB 하나를 쓰면 상대의 주문이 보여야 위 테스트가 뜻을 갖는다.
func TestSharedDatabaseLeaks(t *testing.T) {
	first, url := runStore(t)
	second := openStore(t, url)
	add(t, first, demo.Order{ItemID: 1, Quantity: 1})
	add(t, second, demo.Order{ItemID: 2, Quantity: 2})
	if got := list(t, first); len(got) != 2 {
		t.Errorf("list = %v, want both orders", got)
	}
}
