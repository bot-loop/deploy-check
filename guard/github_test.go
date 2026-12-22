package guard

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
)

func testClient(t *testing.T, handler http.HandlerFunc) (*Client, string) {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	c, err := NewClient(server.URL, "o/r", "test-token")
	if err != nil {
		t.Fatal(err)
	}
	return c, server.URL
}

func TestClientPullRequestAndLastPush(t *testing.T) {
	c, _ := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-token" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.RequestURI() {
		case "/repos/o/r/pulls/7":
			_, _ = fmt.Fprint(w, `{"number":7,"user":{"login":"writer"},"head":{"sha":"abc","ref":"feat/x","repo":{"full_name":"f/r"}},"labels":[{"name":"기대값-승인"}]}`)
		case "/repos/f/r/activity?per_page=1&ref=refs%2Fheads%2Ffeat%2Fx":
			_, _ = fmt.Fprint(w, `[{"after":"abc","timestamp":"2026-01-02T03:04:05Z","activity_type":"push","actor":{"login":"pusher"}}]`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})
	pr, err := c.PullRequest(context.Background(), 7)
	if err != nil || pr.Number != 7 || pr.Author != "writer" || pr.HeadSHA != "abc" || pr.HeadRef != "feat/x" ||
		pr.HeadRepo != "f/r" || !slices.Equal(pr.Labels, []string{ApprovalLabel}) {
		t.Fatalf("pr = %+v, err = %v", pr, err)
	}
	push, err := c.LastPush(context.Background(), pr.HeadRepo, pr.HeadRef)
	want := Push{SHA: "abc", Actor: "pusher", At: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)}
	if err != nil || push != want {
		t.Fatalf("push = %+v, err = %v", push, err)
	}
}

func TestLabelEventsFollowsPages(t *testing.T) {
	var base string
	c, url := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("page") == "2" {
			_, _ = fmt.Fprint(w, `[{"id":3,"event":"unlabeled","label":{"name":"기대값-승인"},"actor":{"login":"b","type":"Bot"},"created_at":"2026-01-02T03:04:07Z","performed_via_github_app":{"id":1}}]`)
			return
		}
		w.Header().Set("Link", fmt.Sprintf(`<%s/repositories/1/issues/7/events?per_page=100&page=2>; rel="next", <%s/x>; rel="last"`, base, base))
		_, _ = fmt.Fprint(w, `[{"id":1,"event":"labeled","label":{"name":"기대값-승인"},"actor":{"login":"a","type":"User"},"created_at":"2026-01-02T03:04:05Z","performed_via_github_app":null},
			{"id":2,"event":"labeled","label":{"name":"other"}},{"id":4,"event":"closed"}]`)
	})
	base = url
	events, err := c.LabelEvents(context.Background(), 7, ApprovalLabel)
	want := []LabelEvent{
		{ID: 1, Added: true, Actor: "a", ActorType: "User", At: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)},
		{ID: 3, Actor: "b", ActorType: "Bot", ViaApp: true, At: time.Date(2026, 1, 2, 3, 4, 7, 0, time.UTC)},
	}
	if err != nil || !slices.Equal(events, want) {
		t.Fatalf("events = %+v, err = %v", events, err)
	}
}

func TestClientErrors(t *testing.T) {
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		t.Error("API 주소 밖으로 요청함")
		_, _ = fmt.Fprint(w, `[]`)
	}))
	t.Cleanup(other.Close)
	cases := map[string]http.HandlerFunc{
		"forbidden": func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusForbidden)
			_, _ = fmt.Fprint(w, `[]`)
		},
		"truncated": func(w http.ResponseWriter, _ *http.Request) { _, _ = fmt.Fprint(w, `[{"id":1`) },
		"too_large": func(w http.ResponseWriter, _ *http.Request) {
			_, _ = fmt.Fprint(w, `[]`+strings.Repeat(" ", maxResponse))
		},
		"other_host": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Link", fmt.Sprintf(`<%s/next>; rel="next"`, other.URL))
			_, _ = fmt.Fprint(w, `[]`)
		},
		"second_page_fails": func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Query().Get("page") != "" {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			w.Header().Set("Link", fmt.Sprintf(`<http://%s/next?page=2>; rel="next"`, r.Host))
			_, _ = fmt.Fprint(w, `[]`)
		},
	}
	for name, handler := range cases {
		t.Run(name, func(t *testing.T) {
			c, _ := testClient(t, handler)
			if events, err := c.LabelEvents(context.Background(), 7, ApprovalLabel); err == nil {
				t.Fatalf("events = %+v, want error", events)
			}
		})
	}
	t.Run("no_activity", func(t *testing.T) {
		c, _ := testClient(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = fmt.Fprint(w, `[]`) })
		if push, err := c.LastPush(context.Background(), "o/r", "b"); err == nil {
			t.Fatalf("push = %+v, want error", push)
		}
	})
	for _, apiURL := range []string{"api.github.com", "://"} {
		if _, err := NewClient(apiURL, "o/r", "t"); err == nil {
			t.Errorf("NewClient(%q) = nil error", apiURL)
		}
	}
}
