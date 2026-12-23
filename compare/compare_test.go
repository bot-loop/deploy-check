package compare

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bot-loop/deploy-check/demo"
	"github.com/bot-loop/deploy-check/run"
)

func serve(t *testing.T, h http.HandlerFunc) string {
	t.Helper()
	s := httptest.NewServer(h)
	t.Cleanup(s.Close)
	return s.URL
}

func reply(body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, body)
	}
}

func get(names ...string) Requests {
	r := Requests{Service: "demo", Digest: "sha256:abc"}
	for _, n := range names {
		r.Items = append(r.Items, Request{Name: n, Method: http.MethodGet, Path: "/" + n})
	}
	return r
}

func config(primary, secondary, candidate string) Config {
	return Config{
		Primary: primary, Secondary: secondary, Candidate: candidate,
		TargetVersion: "v2", Requests: get("a"), Repeat: 3, Timeout: time.Minute,
	}
}

func compareRun(t *testing.T, c Config) Report {
	t.Helper()
	r, err := Run(context.Background(), c)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func only(t *testing.T, r Report) RequestResult {
	t.Helper()
	if len(r.Requests) != 1 {
		t.Fatalf("requests = %+v", r.Requests)
	}
	return r.Requests[0]
}

func wantVerdict(t *testing.T, r Report, v run.Verdict, reason run.Reason) {
	t.Helper()
	got := only(t, r)
	if got.Verdict != v || got.Reason != reason || r.Verdict != v || r.Reason != reason {
		t.Fatalf("verdict = %s %s (전체 %s %s), want %s %s",
			got.Verdict, got.Reason, r.Verdict, r.Reason, v, reason)
	}
}

func TestCompareSameVersion(t *testing.T) {
	cfg := demo.Config{Version: "v1"}
	// 응답마다 2ms를 늦춰 /time의 값이 요청마다 다르게 한다.
	server := func() string {
		h := demo.NewHandler(cfg)
		return serve(t, func(w http.ResponseWriter, r *http.Request) {
			time.Sleep(2 * time.Millisecond)
			h.ServeHTTP(w, r)
		})
	}
	c := config(server(), server(), server())
	c.Requests, c.AllowWrites = demoRequests(t), true
	r := compareRun(t, c)
	if r.Verdict != run.Pass {
		t.Fatalf("report = %+v", r)
	}
	for _, q := range r.Requests {
		var noise []string
		if q.Name == "time" {
			noise = []string{"body:/now value"}
		}
		if len(q.Differences) != 0 || !slices.Equal(q.Noise, noise) || q.Verdict != run.Pass {
			t.Errorf("%s: %+v", q.Name, q)
		}
	}
}

func demoRequests(t *testing.T) Requests {
	t.Helper()
	r, err := LoadRequests("testdata/requests/demo.yaml")
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// 지연은 이 비교의 범위 밖이라 delay 돌연변이는 통과한다.
func TestCompareDemoMutations(t *testing.T) {
	requests := demoRequests(t)
	primary := serve(t, demo.New("v1", demo.Mutation{}).ServeHTTP)
	secondary := serve(t, demo.New("v1", demo.Mutation{}).ServeHTTP)
	checked := 0
	for _, m := range demo.Mutations() {
		if m.Kind == demo.KindDelay && m.Name != "delay-time" {
			continue
		}
		checked++
		t.Run(m.Name, func(t *testing.T) {
			c := config(primary, secondary, serve(t, demo.New("v2", m).ServeHTTP))
			c.Requests, c.AllowWrites = requests, true
			r := compareRun(t, c)
			want := run.Fail
			if m.Kind == demo.KindDelay {
				want = run.Pass
			}
			if r.Verdict != want {
				t.Fatalf("verdict = %s, want %s: %+v", r.Verdict, want, r.Requests)
			}
			for _, q := range r.Requests {
				wantRequest := run.Pass
				if q.Name == string(m.Case) {
					wantRequest = want
				}
				if q.Verdict != wantRequest {
					t.Errorf("%s: verdict = %s, want %s", q.Name, q.Verdict, wantRequest)
				}
			}
		})
	}
	if checked != 15 {
		t.Fatalf("확인한 돌연변이 = %d, want 15", checked)
	}
}

func TestCompareSendsCandidateBetween(t *testing.T) {
	var order []string
	record := func(name string) string {
		return serve(t, func(w http.ResponseWriter, r *http.Request) {
			// 요청은 하나씩 차례로 오므로 잠금이 필요 없다.
			order = append(order, name+r.URL.Path)
			reply(`{}`)(w, r)
		})
	}
	c := config(record("p"), record("s"), record("c"))
	c.Requests, c.Repeat = get("a", "b"), 2
	compareRun(t, c)
	want := "p/a c/a s/a p/a c/a s/a p/b c/b s/b p/b c/b s/b"
	if got := strings.Join(order, " "); got != want {
		t.Fatalf("순서 = %s", got)
	}
}

// 세 서버가 시계 하나를 함께 쓴다.
func TestCompareSecondBoundary(t *testing.T) {
	clock := func(value func(n int64) int64) Report {
		var n atomic.Int64
		h := func(w http.ResponseWriter, r *http.Request) {
			reply(fmt.Sprintf(`{"now":%d}`, value(n.Add(1)-1)))(w, r)
		}
		return compareRun(t, config(serve(t, h), serve(t, h), serve(t, h)))
	}
	t.Run("every_request", func(t *testing.T) {
		r := clock(func(n int64) int64 { return n })
		wantVerdict(t, r, run.Pass, "")
		if q := only(t, r); len(q.Differences) != 0 || !slices.Equal(q.Noise, []string{"body:/now value"}) {
			t.Fatalf("result = %+v", q)
		}
	})
	// 1초 경계가 요청 사이의 세 위치에 각각 오게 한다.
	for offset := range int64(3) {
		t.Run(fmt.Sprintf("offset_%d", offset), func(t *testing.T) {
			r := clock(func(n int64) int64 { return (n + offset) / 3 })
			wantVerdict(t, r, run.Pass, "")
			if q := only(t, r); len(q.Differences) != 0 {
				t.Fatalf("거짓 차이: %+v", q.Differences)
			}
		})
	}
}

func TestCompareRequestError(t *testing.T) {
	for i, name := range []string{"primary", "secondary", "candidate"} {
		t.Run(name, func(t *testing.T) {
			urls := []string{serve(t, reply(`{}`)), serve(t, reply(`{}`)), ""}
			urls[2] = serve(t, reply(`{}`))
			closed := httptest.NewServer(reply(`{}`))
			closed.Close()
			urls[i] = closed.URL
			r := compareRun(t, config(urls[0], urls[1], urls[2]))
			wantVerdict(t, r, run.Undecidable, run.RequestError)
		})
	}
	t.Run("body_read", func(t *testing.T) {
		short := serve(t, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Length", "10")
			_, _ = io.WriteString(w, "{}")
		})
		r := compareRun(t, config(serve(t, reply(`{}`)), serve(t, reply(`{}`)), short))
		wantVerdict(t, r, run.Undecidable, run.RequestError)
	})
}

// 앞 대상이 상한을 넘겨도 뒤 대상의 연결 실패가 먼저인 판정이다.
func TestCompareRequestErrorBeforeResponseLimit(t *testing.T) {
	big := `"` + strings.Repeat("a", maxBody) + `"`
	closed := httptest.NewServer(reply(`{}`))
	closed.Close()
	for name, urls := range map[string][3]string{
		"primary_over":   {serve(t, reply(big)), serve(t, reply(`{}`)), closed.URL},
		"candidate_over": {serve(t, reply(`{}`)), closed.URL, serve(t, reply(big))},
	} {
		t.Run(name, func(t *testing.T) {
			wantVerdict(t, compareRun(t, config(urls[0], urls[1], urls[2])), run.Undecidable, run.RequestError)
		})
	}
}

// rawHTTPS는 ClientHello를 받으면 answer를 그대로 보내는 서버의 https 주소를 돌려준다.
// 클라이언트가 끊을 때까지 연결을 닫지 않는다.
func rawHTTPS(t *testing.T, answer string) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer func() { _ = conn.Close() }()
				if _, err := conn.Read(make([]byte, 1)); err != nil {
					return
				}
				_, _ = io.WriteString(conn, answer)
				_, _ = io.Copy(io.Discard, conn)
			}()
		}
	}()
	return "https://" + l.Addr().String()
}

func TestCompareRequestErrorCause(t *testing.T) {
	closed := httptest.NewServer(reply(`{}`))
	closed.Close()
	untrusted := httptest.NewUnstartedServer(reply(`{}`))
	untrusted.Config.ErrorLog = log.New(io.Discard, "", 0)
	untrusted.StartTLS()
	t.Cleanup(untrusted.Close)
	for name, tc := range map[string]struct{ candidate, cause string }{
		"refused":     {closed.URL, causeRefused},
		"certificate": {untrusted.URL, causeTLS},
		"tls_to_http": {strings.Replace(serve(t, reply(`{}`)), "http://", "https://", 1), causeTLS},
		"dns":         {"http://deploy-check.invalid", causeDNS},
		// TLS도 HTTP도 아닌 바이트는 tls.RecordHeaderError가 된다.
		"not_tls_nor_http": {rawHTTPS(t, "SSH-2.0-demo\r\n"), causeTLS},
		// 빈 handshake 레코드는 이쪽이 경고를 보내는 local error가 된다.
		"local_error": {rawHTTPS(t, "\x16\x03\x03\x00\x00"), causeTLS},
		"body_read": {serve(t, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Length", "10")
			_, _ = io.WriteString(w, "{}")
		}), causeBodyRead},
		"closed_without_response": {serve(t, func(http.ResponseWriter, *http.Request) {
			panic(http.ErrAbortHandler)
		}), causeOther},
	} {
		t.Run(name, func(t *testing.T) {
			r := compareRun(t, config(serve(t, reply(`{}`)), serve(t, reply(`{}`)), tc.candidate))
			wantVerdict(t, r, run.Undecidable, run.RequestError)
			if got := only(t, r).Cause; got != tc.cause {
				t.Fatalf("cause = %q, want %q", got, tc.cause)
			}
		})
	}
}

// 30초 상한과 상대가 보낸 TLS 경고는 서버로 만들기 어려워 오류 값으로 확인한다.
func TestCauseOf(t *testing.T) {
	for name, tc := range map[string]struct {
		err   error
		cause string
	}{
		"deadline":     {&url.Error{Op: "Get", Err: context.DeadlineExceeded}, causeTimeout},
		"net_timeout":  {&net.OpError{Op: "dial", Err: os.ErrDeadlineExceeded}, causeTimeout},
		"body_timeout": {fmt.Errorf("%w: %w", errBodyRead, context.DeadlineExceeded), causeTimeout},
		"alert":        {&net.OpError{Op: "remote error", Err: errors.New("tls: bad certificate")}, causeTLS},
	} {
		if got := causeOf(tc.err); got != tc.cause {
			t.Errorf("%s: %q, want %q", name, got, tc.cause)
		}
	}
}

func TestCompareInterrupted(t *testing.T) {
	stop := make(chan struct{})
	slow := func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-stop:
		}
	}
	c := config(serve(t, slow), serve(t, slow), serve(t, slow))
	t.Cleanup(func() { close(stop) }) // 서버를 닫기 전에 실행됨
	c.Requests, c.Timeout = get("a", "b"), 100*time.Millisecond

	check := func(t *testing.T, r Report, want run.Reason) {
		t.Helper()
		if r.Verdict != run.Undecidable || r.Reason != want || len(r.Requests) != 2 {
			t.Fatalf("report = %+v", r)
		}
		for _, q := range r.Requests {
			// 끊긴 요청은 대상의 오류가 아니라 원인을 싣지 않는다.
			if q.Verdict != run.Undecidable || q.Reason != want || q.Cause != "" {
				t.Errorf("%s: %s %s %q", q.Name, q.Verdict, q.Reason, q.Cause)
			}
		}
	}
	check(t, compareRun(t, c), run.Timeout)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	r, err := Run(ctx, c)
	if err != nil {
		t.Fatal(err)
	}
	check(t, r, run.Cancelled)
}

func TestCompareResponseLimit(t *testing.T) {
	for name, body := range map[string]string{
		"body":  `"` + strings.Repeat("a", maxBody) + `"`,
		"facts": "[" + strings.Repeat("1,", maxFacts) + "1]",
	} {
		t.Run(name, func(t *testing.T) {
			big := serve(t, reply(body))
			r := compareRun(t, config(serve(t, reply(body)), big, serve(t, reply(body))))
			wantVerdict(t, r, run.Undecidable, run.ResponseLimit)
		})
	}
	t.Run("at_limit", func(t *testing.T) {
		body := `"` + strings.Repeat("a", maxBody-2) + `"`
		r := compareRun(t, config(serve(t, reply(body)), serve(t, reply(body)), serve(t, reply(body))))
		wantVerdict(t, r, run.Pass, "")
	})
}

func TestCompareBaselineUnstable(t *testing.T) {
	var n atomic.Int64
	flaky := func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(200 + int(n.Add(1)%2)) }
	ok := func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(200) }
	// status 잡음은 차이가 있어도 판정 불가다.
	other := reply(`{"a":1}`)
	r := compareRun(t, config(serve(t, ok), serve(t, flaky), serve(t, other)))
	wantVerdict(t, r, run.Undecidable, run.BaselineNoisy)
}

// 본문의 타입이 기존 버전끼리 다르면 본문에는 비교할 것이 없다.
func TestCompareAllNoise(t *testing.T) {
	number, text := serve(t, reply(`1`)), serve(t, reply(`"a"`))
	r := compareRun(t, config(number, text, serve(t, reply(`1`))))
	wantVerdict(t, r, run.Undecidable, run.NoComparable)
	if q := only(t, r); q.Compared != 2 { // status, content-type
		t.Fatalf("compared = %d", q.Compared)
	}
}

// JSON이 아닌 본문이 기존 둘끼리 다르면 본문에는 비교할 것이 없다.
func TestCompareNotJSONAllNoise(t *testing.T) {
	plain := func(body string) string {
		return serve(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, body) })
	}
	r := compareRun(t, config(plain("one"), plain("two"), plain("broken")))
	wantVerdict(t, r, run.Undecidable, run.NoComparable)
}

func TestCompareNotJSON(t *testing.T) {
	plain := func(body string) string {
		return serve(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, body) })
	}
	r := compareRun(t, config(plain("old"), plain("old"), plain("new")))
	wantVerdict(t, r, run.Fail, "")
	if d := only(t, r).Differences; len(d) != 1 || d[0].Field != "body" || d[0].Part != "value" {
		t.Fatalf("differences = %+v", d)
	}
}

func TestOverall(t *testing.T) {
	pass := RequestResult{Verdict: run.Pass}
	fail := RequestResult{Verdict: run.Fail}
	timeout := RequestResult{Verdict: run.Undecidable, Reason: run.Timeout}
	limit := RequestResult{Verdict: run.Undecidable, Reason: run.ResponseLimit}
	for _, tc := range []struct {
		in      []RequestResult
		verdict run.Verdict
		reason  run.Reason
	}{
		{[]RequestResult{pass}, run.Pass, ""},
		{[]RequestResult{pass, limit, timeout}, run.Undecidable, run.ResponseLimit},
		{[]RequestResult{limit, fail}, run.Fail, ""},
	} {
		if v, r := overall(tc.in); v != tc.verdict || r != tc.reason {
			t.Errorf("%+v: %s %s", tc.in, v, r)
		}
	}
}

func TestCompareRequestAsWritten(t *testing.T) {
	var got []string
	h := func(w http.ResponseWriter, r *http.Request) {
		data, _ := io.ReadAll(r.Body)
		got = append(got, fmt.Sprintf("%s %s %s %s %s",
			r.Method, r.URL.RequestURI(), r.Header.Get("Content-Type"), r.Header.Get("X-A"), data))
		reply(`{}`)(w, r)
	}
	c := config(serve(t, h), serve(t, h), serve(t, h))
	c.Repeat, c.AllowWrites = 1, true
	c.Requests = Requests{Items: []Request{{
		Name: "a", Method: http.MethodPost, Path: "/a?q=1", Headers: map[string]string{"X-A": "b"}, Body: []byte(`{}`),
	}}}
	compareRun(t, c)
	want := "POST /a?q=1 application/json b {}"
	if !slices.Equal(got, []string{want, want, want}) {
		t.Fatalf("요청 = %q", got)
	}
}

func TestCompareDoesNotFollowRedirect(t *testing.T) {
	var followed atomic.Bool
	elsewhere := serve(t, func(http.ResponseWriter, *http.Request) { followed.Store(true) })
	moved := serve(t, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, elsewhere, http.StatusFound)
	})
	r := compareRun(t, config(serve(t, reply(`{}`)), serve(t, reply(`{}`)), moved))
	if followed.Load() || r.Verdict != run.Fail {
		t.Fatalf("followed = %v, report = %+v", followed.Load(), r)
	}
}

func TestCompareRejectsSameTarget(t *testing.T) {
	const a, b, c = "http://127.0.0.1:1001", "http://127.0.0.1:1002", "http://127.0.0.1:1003"
	for name, urls := range map[string][3]string{
		"primary_secondary":   {a, a, c},
		"primary_candidate":   {a, b, a},
		"secondary_candidate": {a, b, b},
		"trailing_slash":      {a, b, a + "/"},
		"default_port":        {"http://example.test", b, "http://EXAMPLE.test.:80"},
		"https_port":          {"https://example.test", b, "https://example.test:443"},
		"mapped_ip":           {a, b, "http://[::ffff:127.0.0.1]:1001"},
		"other_scheme":        {a, b, "https://127.0.0.1:1001"},
		"localhost_name":      {a, b, "http://localhost:1001"},
		"ipv6_loopback":       {"http://[::1]:1001", b, "http://LOCALHOST.:1001"},
		"leading_zero_port":   {a, b, "http://127.0.0.1:01001"},
		"zero_default_port":   {"http://example.test", b, "http://example.test:080"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := Run(context.Background(), config(urls[0], urls[1], urls[2]))
			if !errors.Is(err, run.ErrInput) || !strings.Contains(err.Error(), "서로 달라야") {
				t.Fatalf("err = %v", err)
			}
		})
	}
}

func TestCompareRejectsInput(t *testing.T) {
	var sent atomic.Int64
	h := func(http.ResponseWriter, *http.Request) { sent.Add(1) }
	for name, change := range map[string]func(*Config){
		"target":         func(c *Config) { c.Candidate = "127.0.0.1:1" },
		"target_version": func(c *Config) { c.TargetVersion = "" },
		"no_requests":    func(c *Config) { c.Requests = Requests{} },
		"repeat_zero":    func(c *Config) { c.Repeat = 0 },
		"repeat_eleven":  func(c *Config) { c.Repeat = 11 },
		"timeout":        func(c *Config) { c.Timeout = 0 },
		// 쓰기 요청이 뒤에 있어도 앞 요청을 보내지 않는다.
		"write": func(c *Config) {
			c.Requests.Items = append(c.Requests.Items, Request{Name: "w", Method: http.MethodDelete, Path: "/w"})
		},
	} {
		t.Run(name, func(t *testing.T) {
			c := config(serve(t, h), serve(t, h), serve(t, h))
			change(&c)
			if _, err := Run(context.Background(), c); !errors.Is(err, run.ErrInput) {
				t.Fatalf("err = %v", err)
			}
		})
	}
	if sent.Load() != 0 {
		t.Fatalf("보낸 요청 = %d", sent.Load())
	}
}

// 보고의 모양은 #16과 사람이 읽는 형식이다.
func TestReportJSON(t *testing.T) {
	r := compareRun(t, config(serve(t, reply(`{}`)), serve(t, reply(`{}`)), serve(t, reply(`{}`))))
	data, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), `"logs"`) {
		t.Errorf("로그를 비교하지 않았는데 logs가 있음: %s", data)
	}
	for _, want := range []string{
		`"schema_version":1`, `"service":"demo"`, `"target_version":"v2"`, `"requests_digest":"sha256:abc"`,
		`"repeat":3`, `"verdict":"pass"`, `"noise":[]`, `"differences":[]`, `"path":"/a"`,
	} {
		if !strings.Contains(string(data), want) {
			t.Errorf("%s 없음: %s", want, data)
		}
	}
}
