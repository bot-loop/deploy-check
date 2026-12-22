package demo

import (
	"bytes"
	"encoding/json"
	"net/http"
	"slices"
	"testing"
	"time"
)

// logged는 요청을 보내고 늘어난 로그의 종류를 돌려준다.
func logged(t *testing.T, h http.Handler, buf *bytes.Buffer, r request) []LogKind {
	t.Helper()
	buf.Reset()
	send(t, h, r)
	var kinds []LogKind
	dec := json.NewDecoder(buf)
	dec.DisallowUnknownFields()
	for dec.More() {
		var line struct {
			Time    string  `json:"time"`
			Event   LogKind `json:"event"`
			Version string  `json:"version"`
		}
		if err := dec.Decode(&line); err != nil {
			t.Fatal(err)
		}
		if _, err := time.Parse(timeLayout, line.Time); err != nil || line.Version != "v2" {
			t.Fatalf("line = %+v", line)
		}
		kinds = append(kinds, line.Event)
	}
	return kinds
}

var caseLogs = map[Case]LogKind{
	caseHealth: "", caseItems: "items_listed", caseItem: "item_viewed", caseItemMissing: "item_not_found",
	caseOrder: "order_created", caseOrderInvalid: "order_rejected", caseTime: "",
}

func TestDropLogRemovesOnlyItsKind(t *testing.T) {
	for _, drop := range append([]LogKind{""}, LogKinds()...) {
		t.Run(string(drop), func(t *testing.T) {
			var buf bytes.Buffer
			h := NewHandler(Config{Version: "v2", Log: &buf, DropLog: drop})
			for c, kind := range caseLogs {
				var want []LogKind
				if kind != "" && kind != drop {
					want = []LogKind{kind}
				}
				if got := logged(t, h, &buf, requests[c]); !slices.Equal(got, want) {
					t.Errorf("%s: kinds = %v, want %v", c, got, want)
				}
			}
		})
	}
}

func TestEveryOrderRejectionLogs(t *testing.T) {
	var buf bytes.Buffer
	h := NewHandler(Config{Version: "v2", Log: &buf})
	for _, body := range []string{``, `{"item_id":4,"quantity":1}`, `{"item_id":1,"quantity":0}`} {
		got := logged(t, h, &buf, request{http.MethodPost, "/orders", body})
		if !slices.Equal(got, []LogKind{"order_rejected"}) {
			t.Errorf("%q: kinds = %v", body, got)
		}
	}
}

func TestParseLogKind(t *testing.T) {
	for _, k := range append([]LogKind{""}, LogKinds()...) {
		if got, err := ParseLogKind(string(k)); err != nil || got != k {
			t.Errorf("ParseLogKind(%q) = %q, %v", k, got, err)
		}
	}
	if _, err := ParseLogKind("order_deleted"); err == nil {
		t.Error("모르는 이름을 받음")
	}
}
