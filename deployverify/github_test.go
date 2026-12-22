package deployverify

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/bot-loop/deploy-check/ghapi"
)

func TestGitHubFiles(t *testing.T) {
	for name, tc := range map[string]struct {
		file, commit int
		size         int
		ok, notFound bool
	}{
		"found":     {200, 200, 10, true, false},
		"removed":   {404, 200, 0, false, true},
		"no_access": {404, 404, 0, false, false},
		"forbidden": {403, 200, 0, false, false},
		"at_limit":  {200, 200, maxFile, true, false},
		"too_large": {200, 200, maxFile + 1, false, false},
	} {
		t.Run(name, func(t *testing.T) {
			var requests []string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests = append(requests, r.URL.EscapedPath()+"?"+r.URL.RawQuery)
				if strings.Contains(r.URL.Path, "/git/commits/") {
					w.WriteHeader(tc.commit)
					_, _ = fmt.Fprint(w, `{}`)
					return
				}
				w.WriteHeader(tc.file)
				_, _ = fmt.Fprint(w, strings.Repeat("x", tc.size))
			}))
			t.Cleanup(srv.Close)
			client, err := ghapi.New(srv.URL, "t")
			if err != nil {
				t.Fatal(err)
			}
			files := GitHubFiles{Client: client, APIURL: srv.URL + "/"}
			data, err := files.ReadFile(context.Background(), "o/r", "apps/a b/?.yaml", after)
			if (err == nil) != tc.ok || errors.Is(err, ghapi.ErrNotFound) != tc.notFound || (tc.ok && len(data) != tc.size) {
				t.Errorf("len = %d, err = %v", len(data), err)
			}
			want := "/repos/o/r/contents/apps/a%20b/%3F.yaml?ref=" + after
			if requests[0] != want {
				t.Errorf("request = %q", requests[0])
			}
		})
	}
}
