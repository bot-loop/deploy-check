// Package pgstore는 데모 서비스의 주문을 Postgres에 저장한다.
package pgstore

import (
	"context"
	_ "embed"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bot-loop/deploy-check/demo"
)

// Schema는 템플릿 DB에 적용하는 SQL이다.
//
//go:embed schema.sql
var Schema string

// Store는 demo.OrderStore다.
type Store struct{ pool *pgxpool.Pool }

var _ demo.OrderStore = (*Store)(nil)

// Open은 접속해 본 뒤 저장소를 돌려준다.
func Open(ctx context.Context, url string) (*Store, error) {
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		return nil, fmt.Errorf("database: %w", err)
	}
	// pool은 첫 질의까지 접속하지 않는다.
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("database: %w", err)
	}
	return &Store{pool}, nil
}

// Close는 접속을 모두 닫는다.
func (s *Store) Close() { s.pool.Close() }

// Add는 주문 하나를 저장한다.
func (s *Store) Add(ctx context.Context, o demo.Order) error {
	_, err := s.pool.Exec(ctx, "INSERT INTO orders (item_id, quantity) VALUES ($1, $2)", o.ItemID, o.Quantity)
	return err
}

// List는 주문을 넣은 순서로 돌려준다.
func (s *Store) List(ctx context.Context) ([]demo.Order, error) {
	rows, err := s.pool.Query(ctx, "SELECT item_id, quantity FROM orders ORDER BY id")
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[demo.Order])
}
