// Package demo는 배포 확인을 시험할 대상 HTTP 서비스다. 상태를 저장하지 않는다.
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
)

const (
	maxOrderBody = 4 << 10
	timeLayout   = "2006-01-02T15:04:05.000Z"
)

type product struct {
	ID    int    `json:"id"`
	Name  string `json:"name"`
	Price int    `json:"price"`
}

var products = []product{{1, "pen", 1200}, {2, "notebook", 3500}, {3, "eraser", 700}}

type service struct {
	mutation Mutation
}

// New는 데모 서비스 핸들러를 만든다. version은 X-Demo-Version 헤더에 싣고,
// m은 응답 하나에 넣는 돌연변이다.
func New(version string, m Mutation) http.Handler {
	s := service{mutation: m}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", s.health)
	mux.HandleFunc("GET /items", s.items)
	mux.HandleFunc("GET /items/{id}", s.item)
	mux.HandleFunc("POST /orders", s.order)
	mux.HandleFunc("GET /time", s.now)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Demo-Version", version)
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
	s.respond(w, r, caseItems, http.StatusOK, map[string]any{"items": products, "total": len(products)})
}

func (s service) item(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	i := slices.IndexFunc(products, func(p product) bool { return strconv.Itoa(p.ID) == id })
	if i < 0 {
		s.respond(w, r, caseItemMissing, http.StatusNotFound, errorBody("not_found"))
		return
	}
	p := products[i]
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
		s.respond(w, r, "", http.StatusBadRequest, errorBody("invalid_json"))
		return
	}
	if req.ItemID == nil {
		s.respond(w, r, caseOrderInvalid, http.StatusUnprocessableEntity, errorBody("item_id_required"))
		return
	}
	i := slices.IndexFunc(products, func(p product) bool { return p.ID == *req.ItemID })
	if i < 0 {
		s.respond(w, r, "", http.StatusUnprocessableEntity, errorBody("unknown_item"))
		return
	}
	if req.Quantity < 1 {
		s.respond(w, r, "", http.StatusUnprocessableEntity, errorBody("invalid_quantity"))
		return
	}
	p := products[i]
	s.respond(w, r, caseOrder, http.StatusCreated, map[string]any{
		"order_id":    fmt.Sprintf("order-%d-%d", p.ID, req.Quantity),
		"item_id":     p.ID,
		"quantity":    req.Quantity,
		"total_price": p.Price * req.Quantity,
	})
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
