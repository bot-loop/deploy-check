// Package demo는 배포 확인을 시험할 대상 HTTP 서비스다. 저장소를 주면 주문을 저장한다.
package demo

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/bot-loop/deploy-check/internal/neutral"
)

const (
	maxOrderBody = 4 << 10
	// maxQuantity는 total_price가 넘치지 않게 하는 주문 수량 상한이다.
	maxQuantity = 10000
	timeLayout  = "2006-01-02T15:04:05.000Z"
)

type product struct {
	ID    int    `json:"id"`
	Name  string `json:"name"`
	Price int    `json:"price"`
}

var products = []product{{1, "pen", 1200}, {2, "notebook", 3500}, {3, "eraser", 700}}

// Config는 데모 서비스의 설정이다.
type Config struct {
	Version  string     // X-Demo-Version 헤더의 값
	Mutation Mutation   // 응답 하나에 넣는 돌연변이
	Orders   OrderStore // nil이면 주문을 저장하지 않고 GET /orders가 없음
	Log      io.Writer  // nil이면 로그를 쓰지 않음
	DropLog  LogKind    // 이 종류의 로그만 쓰지 않는 돌연변이
}

type service struct {
	mutation Mutation
	orders   OrderStore
	log      *logger
}

// New는 주문을 저장하지 않는 데모 서비스 핸들러를 만든다.
func New(version string, m Mutation) http.Handler {
	return NewHandler(Config{Version: version, Mutation: m})
}

// NewHandler는 c로 데모 서비스 핸들러를 만든다.
func NewHandler(c Config) http.Handler {
	s := service{
		mutation: c.Mutation, orders: c.Orders,
		log: &logger{w: c.Log, version: c.Version, drop: c.DropLog},
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", s.health)
	mux.HandleFunc("GET /items", s.items)
	mux.HandleFunc("GET /items/{id}", s.item)
	mux.HandleFunc("POST /orders", s.order)
	if c.Orders != nil {
		mux.HandleFunc("GET /orders", s.listOrders)
	}
	mux.HandleFunc("GET /time", s.now)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Demo-Version", c.Version)
		mux.ServeHTTP(w, r)
	})
}

// CheckAddr는 addr의 호스트가 127.0.0.1이고 포트 번호가 있는지 본다.
func CheckAddr(addr string) error {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("addr %q: %w", addr, err)
	}
	if host != "127.0.0.1" {
		return fmt.Errorf("addr %q: host must be 127.0.0.1", addr)
	}
	if _, err := strconv.ParseUint(port, 10, 16); err != nil {
		return fmt.Errorf("addr %q: port must be a number from 0 to 65535", addr)
	}
	return nil
}

func (s service) health(w http.ResponseWriter, r *http.Request) {
	s.respond(w, r, caseHealth, http.StatusOK, map[string]any{"status": "ok"})
}

func (s service) items(w http.ResponseWriter, r *http.Request) {
	s.log.write(logItemsListed)
	s.respond(w, r, caseItems, http.StatusOK, map[string]any{"items": products, "total": len(products)})
}

func (s service) item(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	i := slices.IndexFunc(products, func(p product) bool { return strconv.Itoa(p.ID) == id })
	if i < 0 {
		s.log.write(logItemNotFound)
		s.respond(w, r, caseItemMissing, http.StatusNotFound, errorBody("not_found"))
		return
	}
	p := products[i]
	s.log.write(logItemViewed)
	s.respond(w, r, caseItem, http.StatusOK, map[string]any{"id": p.ID, "name": p.Name, "price": p.Price})
}

func (s service) order(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ItemID   *int `json:"item_id"`
		Quantity int  `json:"quantity"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxOrderBody))
	dec.DisallowUnknownFields()
	// 값 뒤에 남은 내용이 있어도 틀린 JSON이다.
	err := dec.Decode(&req)
	if err == nil {
		if _, next := dec.Token(); !errors.Is(next, io.EOF) {
			err = errors.New("trailing data")
		}
	}
	if err != nil {
		s.rejectOrder(w, r, "", http.StatusBadRequest, "invalid_json")
		return
	}
	if req.ItemID == nil {
		s.rejectOrder(w, r, caseOrderInvalid, http.StatusUnprocessableEntity, "item_id_required")
		return
	}
	i := slices.IndexFunc(products, func(p product) bool { return p.ID == *req.ItemID })
	if i < 0 {
		s.rejectOrder(w, r, "", http.StatusUnprocessableEntity, "unknown_item")
		return
	}
	if req.Quantity < 1 || req.Quantity > maxQuantity {
		s.rejectOrder(w, r, "", http.StatusUnprocessableEntity, "invalid_quantity")
		return
	}
	p := products[i]
	if s.orders != nil {
		if err := s.orders.Add(r.Context(), Order{ItemID: p.ID, Quantity: req.Quantity}); err != nil {
			s.storeError(w, r, err)
			return
		}
	}
	s.log.write(logOrderCreated)
	s.respond(w, r, caseOrder, http.StatusCreated, map[string]any{
		"order_id":    orderID(p.ID, req.Quantity),
		"item_id":     p.ID,
		"quantity":    req.Quantity,
		"total_price": p.Price * req.Quantity,
	})
}

func (s service) rejectOrder(w http.ResponseWriter, r *http.Request, c Case, status int, code string) {
	s.log.write(logOrderRejected)
	s.respond(w, r, c, status, errorBody(code))
}

func orderID(itemID, quantity int) string {
	return fmt.Sprintf("order-%d-%d", itemID, quantity)
}

// listOrders는 돌연변이 대상이 아니다.
func (s service) listOrders(w http.ResponseWriter, r *http.Request) {
	orders, err := s.orders.List(r.Context())
	if err != nil {
		s.storeError(w, r, err)
		return
	}
	list := make([]map[string]any, len(orders))
	for i, o := range orders {
		list[i] = map[string]any{"order_id": orderID(o.ItemID, o.Quantity), "item_id": o.ItemID, "quantity": o.Quantity}
	}
	s.respond(w, r, "", http.StatusOK, map[string]any{"orders": list, "total": len(list)})
}

// storeError는 저장소 오류를 로그에만 남긴다. 응답에는 접속 정보가 섞일 수 있는 원문을 싣지 않는다.
func (s service) storeError(w http.ResponseWriter, r *http.Request, err error) {
	// DB 서버가 보낸 문구가 섞인다.
	log.Printf("order store: %s", neutral.Text(err.Error()))
	s.respond(w, r, "", http.StatusInternalServerError, errorBody("store_unavailable"))
}

func (s service) now(w http.ResponseWriter, r *http.Request) {
	s.respond(w, r, caseTime, http.StatusOK, map[string]any{"now": time.Now().UTC().Format(timeLayout)})
}

func errorBody(code string) map[string]any {
	return map[string]any{"error": code}
}

// respond는 c가 돌연변이 대상이면 돌연변이를 적용해 응답한다. c가 빈 값인 응답은 대상이 아니다.
func (s service) respond(w http.ResponseWriter, r *http.Request, c Case, status int, body map[string]any) {
	if s.mutation.Case == c {
		for _, f := range faults {
			if f.c != c {
				continue
			}
			switch s.mutation.Kind {
			case KindStatus:
				status = f.status
			case KindField:
				delete(body, f.field)
			case KindDelay:
				select {
				case <-time.After(MutationDelay):
				case <-r.Context().Done():
					return
				}
			}
		}
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(body); err != nil {
		log.Printf("write response: %v", err)
	}
}
