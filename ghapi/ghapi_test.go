package ghapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func serve(t *testing.T, handler http.HandlerFunc) (*Client, string) {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	c, err := New(srv.URL+"/", "test-token")
	if err != nil {
		t.Fatal(err)
	}
	return c, srv.URL
}

func TestClientReadsJSONAndRaw(t *testing.T) {
	var accepts []string
	c, base := serve(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer test-token" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		accepts = append(accepts, r.Header.Get("Accept"))
		if r.URL.Path == "/raw" {
			_, _ = fmt.Fprint(w, "tag: v1 "+r.URL.Query().Get("ref"))
			return
		}
		w.Header().Set("Link", `<http://`+r.Host+`/json?page=2>; rel="next"`)
		_, _ = fmt.Fprint(w, `{"sha":"abc"}`)
	})
	var out struct{ SHA string }
	next, err := c.JSON(context.Background(), base+"/json", &out)
	if err != nil || out.SHA != "abc" || next != base+"/json?page=2" {
		t.Fatalf("out = %+v, next = %q, err = %v", out, next, err)
	}
	data, err := c.Raw(context.Background(), "/raw", url.Values{"ref": {"abc"}})
	if err != nil || string(data) != "tag: v1 abc" {
		t.Fatalf("data = %q, err = %v", data, err)
	}
	want := []string{"application/vnd.github+json", "application/vnd.github.raw+json"}
	if strings.Join(accepts, ",") != strings.Join(want, ",") {
		t.Errorf("accept = %v", accepts)
	}
}

func TestClientStatusErrors(t *testing.T) {
	for name, tc := range map[string]struct {
		status   int
		notFound bool
	}{"not_found": {404, true}, "forbidden": {403, false}, "server": {500, false}} {
		t.Run(name, func(t *testing.T) {
			c, _ := serve(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(tc.status) })
			_, err := c.Raw(context.Background(), "/x", nil)
			if err == nil || errors.Is(err, ErrNotFound) != tc.notFound {
				t.Errorf("err = %v", err)
			}
		})
	}
}

func TestClientResponseLimit(t *testing.T) {
	c, _ := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, strings.Repeat(" ", MaxResponse+1))
	})
	if _, err := c.Raw(context.Background(), "/x", nil); err == nil {
		t.Fatal("err = nil")
	}
}

func TestClientRejectsOtherHost(t *testing.T) {
	requests := 0
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests++
		_, _ = fmt.Fprint(w, `{}`)
	}))
	t.Cleanup(other.Close)
	c, _ := serve(t, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+"/stolen", http.StatusFound)
	})
	var out struct{}
	t.Run("direct", func(t *testing.T) {
		if _, err := c.JSON(context.Background(), other.URL+"/x", &out); err == nil || requests != 0 {
			t.Errorf("err = %v, requests = %d", err, requests)
		}
	})
	t.Run("redirect", func(t *testing.T) {
		if _, err := c.Raw(context.Background(), "/x", nil); err == nil || requests != 0 {
			t.Errorf("err = %v, requests = %d", err, requests)
		}
	})
}

func TestNewRejectsBadURL(t *testing.T) {
	for _, apiURL := range []string{"api.github.com", "://"} {
		if _, err := New(apiURL, "t"); err == nil {
			t.Errorf("New(%q) = nil error", apiURL)
		}
	}
}
