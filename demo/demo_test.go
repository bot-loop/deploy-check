package demo

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"
)

type request struct {
	method, path, body string
}

var requests = map[Case]request{
	"health":        {http.MethodGet, "/healthz", ""},
	"items":         {http.MethodGet, "/items", ""},
	"item":          {http.MethodGet, "/items/1", ""},
	"item-missing":  {http.MethodGet, "/items/999", ""},
	"order":         {http.MethodPost, "/orders", `{"item_id":1,"quantity":2}`},
	"order-invalid": {http.MethodPost, "/orders", `{"quantity":2}`},
	"time":          {http.MethodGet, "/time", ""},
}

type response struct {
	status int
	header http.Header
	body   map[string]any
}

func send(t *testing.T, h http.Handler, r request) response {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(r.method, r.path, strings.NewReader(r.body)))
	res := response{status: rec.Code, header: rec.Result().Header}
	if err := json.Unmarshal(rec.Body.Bytes(), &res.body); err != nil {
		t.Fatalf("%s %s: body %q: %v", r.method, r.path, rec.Body.String(), err)
	}
	return res
}

// assertBody는 본문을 비교한다. now는 값이 매번 달라서 있는지만 본다.
func assertBody(t *testing.T, got, want map[string]any) {
	t.Helper()
	strip := func(m map[string]any) map[string]any {
		out := map[string]any{}
		for k, v := range m {
			if k == "now" {
				v = nil
			}
			out[k] = v
		}
		return out
	}
	if !reflect.DeepEqual(strip(got), strip(want)) {
		t.Errorf("body = %v, want %v", got, want)
	}
}

func decode(t *testing.T, s string) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(s), &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestResponses(t *testing.T) {
	tests := []struct {
		c      Case
		status int
		body   string
	}{
		{"health", 200, `{"status":"ok"}`},
		{"items", 200, `{"items":[{"id":1,"name":"pen","price":1200},{"id":2,"name":"notebook","price":3500},{"id":3,"name":"eraser","price":700}],"total":3}`},
		{"item", 200, `{"id":1,"name":"pen","price":1200}`},
		{"item-missing", 404, `{"error":"not_found"}`},
		{"order", 201, `{"order_id":"order-1-2","item_id":1,"quantity":2,"total_price":2400}`},
		{"order-invalid", 422, `{"error":"item_id_required"}`},
		{"time", 200, `{"now":""}`},
	}
	h := New("v1", Mutation{})
	for _, tt := range tests {
		t.Run(string(tt.c), func(t *testing.T) {
			got := send(t, h, requests[tt.c])
			if got.status != tt.status {
				t.Errorf("status = %d, want %d", got.status, tt.status)
			}
			if ct := got.header.Get("Content-Type"); ct != "application/json" {
				t.Errorf("Content-Type = %q", ct)
			}
			assertBody(t, got.body, decode(t, tt.body))
		})
	}
}

func TestOrderRejections(t *testing.T) {
	tests := []struct {
		name, body string
		status     int
		code       string
	}{
		{"empty", ``, 400, "invalid_json"},
		{"broken", `{"item_id":`, 400, "invalid_json"},
		{"wrong type", `{"item_id":"1","quantity":1}`, 400, "invalid_json"},
		{"unknown field", `{"item_id":1,"quantity":1,"x":1}`, 400, "invalid_json"},
		{"trailing data", `{"item_id":1,"quantity":1}{}`, 400, "invalid_json"},
		{"too large", `{"item_id":1,"quantity":1}` + strings.Repeat(" ", 4<<10), 400, "invalid_json"},
		{"null item", `{"item_id":null,"quantity":1}`, 422, "item_id_required"},
		{"unknown item", `{"item_id":4,"quantity":1}`, 422, "unknown_item"},
		{"zero quantity", `{"item_id":1,"quantity":0}`, 422, "invalid_quantity"},
		{"too many", `{"item_id":1,"quantity":10001}`, 422, "invalid_quantity"},
		{"overflow", `{"item_id":1,"quantity":9223372036854775807}`, 422, "invalid_quantity"},
		{"no quantity", `{"item_id":1}`, 422, "invalid_quantity"},
	}
	h := New("v1", Mutation{})
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := send(t, h, request{http.MethodPost, "/orders", tt.body})
			if got.status != tt.status {
				t.Errorf("status = %d, want %d", got.status, tt.status)
			}
			assertBody(t, got.body, map[string]any{"error": tt.code})
		})
	}
}

func TestOrderMaxQuantity(t *testing.T) {
	got := send(t, New("v1", Mutation{}), request{http.MethodPost, "/orders", `{"item_id":2,"quantity":10000}`})
	if got.status != http.StatusCreated || got.body["total_price"] != float64(35000000) {
		t.Errorf("status = %d, body = %v", got.status, got.body)
	}
}

func TestVersionHeader(t *testing.T) {
	h := New("v7", Mutation{})
	for c, r := range requests {
		if got := send(t, h, r).header.Get("X-Demo-Version"); got != "v7" {
			t.Errorf("%s: X-Demo-Version = %q", c, got)
		}
	}
	for _, tt := range []struct {
		method, path string
		status       int
	}{
		{http.MethodGet, "/nope", 404},
		{http.MethodDelete, "/items", 405},
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(tt.method, tt.path, nil))
		if rec.Code != tt.status || rec.Header().Get("X-Demo-Version") != "v7" {
			t.Errorf("%s %s: status = %d, header = %v", tt.method, tt.path, rec.Code, rec.Header())
		}
	}
}

func TestTimeFormat(t *testing.T) {
	before := time.Now().Add(-time.Second)
	now, ok := send(t, New("v1", Mutation{}), requests["time"]).body["now"].(string)
	if !ok {
		t.Fatal("now is not a string")
	}
	got, err := time.Parse("2006-01-02T15:04:05.000Z", now)
	if err != nil {
		t.Fatal(err)
	}
	// Z는 레이아웃의 글자라 UTC가 아닌 시각도 통과하므로 현재 시각과도 비교한다.
	if len(now) != 24 || got.Before(before) || got.After(time.Now().Add(time.Second)) {
		t.Errorf("now = %q, want the current UTC time with milliseconds", now)
	}
}

func TestDelayStopsOnCancel(t *testing.T) {
	h := New("v1", Mutation{Name: "delay-health", Kind: KindDelay, Case: "health"})
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	rec := httptest.NewRecorder()
	start := time.Now()
	h.ServeHTTP(rec, httptest.NewRequestWithContext(ctx, http.MethodGet, "/healthz", nil))
	if elapsed := time.Since(start); elapsed >= MutationDelay {
		t.Errorf("elapsed = %v, want the wait to stop with the request", elapsed)
	}
	if rec.Body.Len() != 0 {
		t.Errorf("body = %q, want none", rec.Body.String())
	}
}

func TestCheckAddr(t *testing.T) {
	tests := []struct {
		name, addr string
		ok         bool
	}{
		{"loopback", "127.0.0.1:18080", true},
		{"port zero", "127.0.0.1:0", true},
		{"all interfaces", "0.0.0.0:18080", false},
		{"localhost", "localhost:18080", false},
		{"ipv6", "[::1]:18080", false},
		{"empty host", ":18080", false},
		{"no port", "127.0.0.1", false},
		{"empty port", "127.0.0.1:", false},
		{"named port", "127.0.0.1:http", false},
		{"port out of range", "127.0.0.1:65536", false},
		{"empty", "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := CheckAddr(tt.addr); (err == nil) != tt.ok {
				t.Errorf("CheckAddr(%q) = %v, want ok=%v", tt.addr, err, tt.ok)
			}
		})
	}
}
