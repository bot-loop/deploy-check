package demo

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/bot-loop/deploy-check/internal/neutral/neutraltest"
)

type memoryStore struct {
	orders []Order
	err    error
}

func (m *memoryStore) Add(_ context.Context, o Order) error {
	if m.err == nil {
		m.orders = append(m.orders, o)
	}
	return m.err
}

func (m *memoryStore) List(context.Context) ([]Order, error) { return m.orders, m.err }

var listRequest = request{http.MethodGet, "/orders", ""}

func TestOrdersAreStored(t *testing.T) {
	store := &memoryStore{}
	h := NewHandler(Config{Version: "v1", Orders: store})
	assertBody(t, send(t, h, listRequest).body, decode(t, `{"orders":[],"total":0}`))
	if got := send(t, h, requests["order"]); got.status != http.StatusCreated {
		t.Fatalf("POST status = %d", got.status)
	}
	send(t, h, requests["order-invalid"])
	got := send(t, h, listRequest)
	if got.status != http.StatusOK {
		t.Errorf("status = %d", got.status)
	}
	assertBody(t, got.body, decode(t, `{"orders":[{"order_id":"order-1-2","item_id":1,"quantity":2}],"total":1}`))
}

func TestOrderStoreError(t *testing.T) {
	h := NewHandler(Config{Version: "v1", Orders: &memoryStore{err: errors.New("host=db.example")}})
	for _, r := range []request{requests["order"], listRequest} {
		got := send(t, h, r)
		if got.status != http.StatusInternalServerError {
			t.Errorf("%s: status = %d", r.method, got.status)
		}
		assertBody(t, got.body, map[string]any{"error": "store_unavailable"})
	}
}

// 저장소 오류에는 DB 서버가 보낸 문구가 들어간다.
func TestOrderStoreErrorNeutralizesLog(t *testing.T) {
	h := NewHandler(Config{Version: "v1", Orders: &memoryStore{err: errors.New(neutraltest.CommandText)}})
	for _, r := range []request{requests["order"], listRequest} {
		out := neutraltest.CaptureLog(t)
		send(t, h, r)
		if !strings.Contains(out.String(), "order store: ") {
			t.Errorf("%s: log = %q", r.method, out)
		}
		neutraltest.Check(t, out.String())
	}
}

func TestOrdersNotRegisteredWithoutStore(t *testing.T) {
	rec := httptest.NewRecorder()
	New("v1", Mutation{}).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/orders", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("GET /orders = %d, want 405", rec.Code)
	}
}
