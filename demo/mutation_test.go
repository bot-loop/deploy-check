package demo

import (
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
)

// wantFaults는 설계의 응답 표를 구현과 따로 적은 것이다.
var wantFaults = map[Case]struct {
	status int
	field  string
}{
	"health":        {500, "status"},
	"items":         {500, "total"},
	"item":          {500, "price"},
	"item-missing":  {200, "error"},
	"order":         {500, "order_id"},
	"order-invalid": {201, "error"},
	"time":          {500, "now"},
}

func TestMutationsCoverAllCombinations(t *testing.T) {
	cases := []Case{"health", "items", "item", "item-missing", "order", "order-invalid", "time"}
	var want []Mutation
	for _, k := range []Kind{"status", "field", "delay"} {
		for _, c := range cases {
			want = append(want, Mutation{Name: string(k) + "-" + string(c), Kind: k, Case: c})
		}
	}
	if got := Mutations(); !slices.Equal(got, want) {
		t.Fatalf("Mutations() = %v, want %v", got, want)
	}
	for _, m := range want {
		got, err := ParseMutation(m.Name)
		if err != nil || got != m {
			t.Errorf("ParseMutation(%q) = %v, %v", m.Name, got, err)
		}
	}
	if got, err := ParseMutation(""); err != nil || got != (Mutation{}) {
		t.Errorf(`ParseMutation("") = %v, %v`, got, err)
	}
}

func TestParseMutationUnknown(t *testing.T) {
	for _, name := range []string{"no-such", "status", "status-items ", "status-items,delay-item"} {
		m, err := ParseMutation(name)
		if err == nil {
			t.Errorf("ParseMutation(%q) = %v, want error", name, m)
			continue
		}
		if !strings.Contains(err.Error(), "delay-order-invalid") {
			t.Errorf("error does not list available names: %v", err)
		}
	}
}

func TestEveryMutationChangesItsCase(t *testing.T) {
	for _, m := range Mutations() {
		t.Run(m.Name, func(t *testing.T) {
			t.Parallel()
			base := send(t, New("v1", Mutation{}), requests[m.Case])
			start := time.Now()
			got := send(t, New("v1", m), requests[m.Case])
			elapsed := time.Since(start)

			wantStatus := base.status
			wantBody := maps.Clone(base.body)
			switch m.Kind {
			case KindStatus:
				wantStatus = wantFaults[m.Case].status
			case KindField:
				field := wantFaults[m.Case].field
				if _, ok := wantBody[field]; !ok {
					t.Fatalf("normal response has no field %q: %v", field, base.body)
				}
				delete(wantBody, field)
			case KindDelay:
				if elapsed < 1500*time.Millisecond {
					t.Errorf("elapsed = %v, want at least 1.5s", elapsed)
				}
			default:
				t.Fatalf("unknown kind %q", m.Kind)
			}
			if got.status != wantStatus {
				t.Errorf("status = %d, want %d", got.status, wantStatus)
			}
			assertBody(t, got.body, wantBody)
		})
	}
}

func TestMutationLeavesOtherCases(t *testing.T) {
	others := map[string]request{
		"invalid-json":     {http.MethodPost, "/orders", `{`},
		"unknown-item":     {http.MethodPost, "/orders", `{"item_id":9,"quantity":1}`},
		"invalid-quantity": {http.MethodPost, "/orders", `{"item_id":1,"quantity":0}`},
	}
	for c, req := range requests {
		others[string(c)] = req
	}
	for _, m := range Mutations() {
		t.Run(m.Name, func(t *testing.T) {
			t.Parallel()
			normal, mutated := New("v1", Mutation{}), New("v1", m)
			for name, req := range others {
				if name == string(m.Case) {
					continue
				}
				base := send(t, normal, req)
				start := time.Now()
				got := send(t, mutated, req)
				if elapsed := time.Since(start); elapsed >= MutationDelay {
					t.Errorf("%s: delayed %v", name, elapsed)
				}
				if got.status != base.status {
					t.Errorf("%s: status = %d, want %d", name, got.status, base.status)
				}
				assertBody(t, got.body, base.body)
			}
		})
	}
}
