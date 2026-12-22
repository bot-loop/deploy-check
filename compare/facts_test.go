package compare

import (
	"errors"
	"maps"
	"strings"
	"testing"
)

func mustFacts(t *testing.T, status int, contentType, body string) facts {
	t.Helper()
	f, err := factsOf(status, contentType, []byte(body))
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func TestFactsOf(t *testing.T) {
	got := mustFacts(t, 200, "application/json",
		`{"a/b":1.50,"c~d":[true,null],"big":12345678901234567890,"s":"x"}`)
	want := facts{
		"status":       {"number", "200"},
		"content-type": {"string", "application/json"},
		"body:":        {"object", ""},
		"body:/a~1b":   {"number", "1.50"},
		"body:/c~0d":   {"array", "2"},
		"body:/c~0d/0": {"bool", "true"},
		"body:/c~0d/1": {"null", "null"},
		"body:/big":    {"number", "12345678901234567890"},
		"body:/s":      {"string", "x"},
	}
	if !maps.Equal(got, want) {
		t.Fatalf("facts = %v", got)
	}
}

func TestFactsOfOtherBodies(t *testing.T) {
	if got := mustFacts(t, 204, "", ""); !maps.Equal(got, facts{"status": {"number", "204"}}) {
		t.Errorf("빈 본문 = %v", got)
	}
	for _, body := range []string{"hello", `{"a":1} trailing`} {
		got := mustFacts(t, 200, "", body)
		if v := got["body"]; v.typ != "string" || !strings.HasPrefix(v.value, "sha256:") || len(got) != 2 {
			t.Errorf("%q = %v", body, got)
		}
	}
	if a, b := mustFacts(t, 200, "", "a"), mustFacts(t, 200, "", "b"); a["body"] == b["body"] {
		t.Error("다른 본문의 값이 같음")
	}
}

func TestFactsOfLimit(t *testing.T) {
	// status, 배열, 원소 19,998개가 상한이다.
	array := func(n int) []byte { return []byte("[" + strings.Repeat("1,", n-1) + "1]") }
	if f, err := factsOf(200, "", array(maxFacts-2)); err != nil || len(f) != maxFacts {
		t.Fatalf("상한: len = %d, err = %v", len(f), err)
	}
	if _, err := factsOf(200, "", array(maxFacts-1)); !errors.Is(err, errResponseLimit) {
		t.Fatalf("상한 초과: %v", err)
	}
}
