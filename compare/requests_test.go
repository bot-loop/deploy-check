package compare

import (
	"errors"
	"net/http"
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
		"header_no_space":   one(", headers: {X-A:secret-value}"),
		"header_scalar":     one(", headers: secret-value"),
		"header_tag":        one(", headers: {X-A: !!int secret-value}"),
		"header_alias":      one(", headers: {X-A: *secret-value}"),
		"header_duplicate":  one(", headers: {X-A: secret-value, x-a: secret-other}"),
		"header_control":    one(`, headers: {X-A: "secret-value\n"}`),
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
			// YAML 라이브러리는 긴 값을 앞 7자로 잘라 문구에 싣는다.
			if strings.Contains(err.Error(), "secret-") {
				t.Fatalf("오류에 헤더 값이 있음: %v", err)
			}
		})
	}
	if _, err := LoadRequests(filepath.Join(t.TempDir(), "none.yaml")); !errors.Is(err, run.ErrInput) {
		t.Fatalf("없는 파일: %v", err)
	}
}

func TestLoadRequestsDeniedHeaders(t *testing.T) {
	for _, name := range []string{
		"Host",
		"Authorization", "Proxy-Authorization", "X-Auth", "Cookie", "Set-Cookie", "X-Credential", "X-JWT-Assertion",
		"X-API-Key", "x-api-key", "X_API_KEY", "apikey", "X-Access-Key-Id", "Idempotency-Key", "X-Passwd", "X-Password",
		"X-Client-Secret", "X-Session-Id", "X-Signature-256", "PRIVATE-TOKEN",
	} {
		t.Run(name, func(t *testing.T) {
			_, err := load(t, head+"  - {name: a, method: GET, path: /a, headers: {"+name+": sensitive}}\n")
			want := "헤더 " + http.CanonicalHeaderKey(name) + "는 요청 파일에 넣을 수 없음"
			if !errors.Is(err, run.ErrInput) || !strings.Contains(err.Error(), want) {
				t.Fatalf("err = %v", err)
			}
			if strings.Contains(err.Error(), "sensitive") {
				t.Fatalf("오류에 헤더 값이 있음: %v", err)
			}
		})
	}
}

func TestLoadRequestsAllowedHeaders(t *testing.T) {
	for _, name := range []string{
		"Accept", "Accept-Language", "Content-Type", "Traceparent", "X-Forwarded-Host", "X-Request-Id", "X-Requested-With",
	} {
		r, err := load(t, head+"  - {name: a, method: GET, path: /a, headers: {"+name+": x}}\n")
		if err != nil || r.Items[0].Headers[name] != "x" {
			t.Errorf("%s: requests = %+v, err = %v", name, r, err)
		}
	}
}

func TestLoadRequestsYAMLErrorLine(t *testing.T) {
	_, err := load(t, head+"  - {name: a, method: GET, path: /a}\n  - {name: b, body: x}\n")
	if !errors.Is(err, run.ErrInput) || !strings.Contains(err.Error(), "(5번째 줄)") {
		t.Fatalf("err = %v", err)
	}
}
