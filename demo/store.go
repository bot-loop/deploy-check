package demo

import "context"

// Order는 저장하는 주문 하나다.
type Order struct {
	ItemID, Quantity int
}

// OrderStore는 주문 저장소다.
type OrderStore interface {
	Add(ctx context.Context, o Order) error
	List(ctx context.Context) ([]Order, error) // 넣은 순서
}
