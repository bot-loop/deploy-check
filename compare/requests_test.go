package compare

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bot-loop/deploy-check/run"
)

const head = "schema_version: 1\nservice: demo\nrequests:\n"

func load(t *testing.T, content string) (Requests, error) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "requests.yaml")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return LoadRequests(path)
}

func TestLoadDemoRequests(t *testing.T) {
	r, err := LoadRequests("testdata/requests/demo.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if r.Service != "demo" || len(r.Items) != 7 || !strings.HasPrefix(r.Digest, "sha256:") || len(r.Digest) != 71 {
		t.Fatalf("requests = %+v", r)
	}
	order := r.Items[4]
	if string(order.Body) != `{"item_id":1,"quantity":2}` || order.Headers["X-Request-Source"] != "deploy-check" {
		t.Fatalf("order = %+v, body = %s", order, order.Body)
	}
	if r.Items[0].Body != nil {
		t.Fatalf("본문 없는 요청의 body = %s", r.Items[0].Body)
	}
}

func TestLoadRequests(t *testing.T) {
	one := func(fields string) string { return head + "  - {name: a, method: GET, path: /a" + fields + "}\n" }
	for name, content := range map[string]string{
		"authorization":     one(", headers: {authorization: secret-value}"),
		"cookie":            one(", headers: {Cookie: secret-value}"),
		"host":              one(", headers: {HOST: secret-value}"),
		"header_name":       one(`, headers: {"a b": x}`),
		"header_duplicate":  one(", headers: {X-A: x, x-a: y}"),
		"header_control":    one(`, headers: {X-A: "x\ny"}`),
		"unknown_field":     one(", body: x"),
		"schema_version":    strings.Replace(one(""), "1", "2", 1),
		"service":           strings.Replace(one(""), "demo", "Demo", 1),
		"empty":             head,
		"two_documents":     one("") + "---\n{}\n",
		"name":              strings.Replace(one(""), "name: a", "name: A", 1),
		"name_duplicate":    one("") + "  - {name: a, method: GET, path: /b}\n",
		"method":            strings.Replace(one(""), "GET", "TRACE", 1),
		"path_relative":     strings.Replace(one(""), "/a", "a", 1),
		"path_absolute_url": strings.Replace(one(""), "/a", "'http://example.test/a'", 1),
		"path_scheme_less":  strings.Replace(one(""), "/a", "//example.test/a", 1),
		"path_fragment":     strings.Replace(one(""), "/a", "'/a#b'", 1),
		"path_space":        strings.Replace(one(""), "/a", "'/a b\tc'", 1),
		"json_value":        one(", json: {a: .inf}"),
	} {
		t.Run(name, func(t *testing.T) {
			_, err := load(t, content)
			if !errors.Is(err, run.ErrInput) {
				t.Fatalf("err = %v", err)
			}
			if strings.Contains(err.Error(), "secret-value") {
				t.Fatalf("오류에 헤더 값이 있음: %v", err)
			}
		})
	}
	if _, err := LoadRequests(filepath.Join(t.TempDir(), "none.yaml")); !errors.Is(err, run.ErrInput) {
		t.Fatalf("없는 파일: %v", err)
	}
}
