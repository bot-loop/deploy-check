package compare

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bot-loop/deploy-check/demo"
	"github.com/bot-loop/deploy-check/run"
)

func line(kind string) string { return `{"event":"` + kind + `"}` + "\n" }

func appendFile(t *testing.T, path, text string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		t.Error(err)
		return
	}
	_, werr := f.WriteString(text)
	if err := errors.Join(werr, f.Close()); err != nil {
		t.Error(err)
	}
}

func logFiles(t *testing.T) LogConfig {
	t.Helper()
	dir := t.TempDir()
	c := LogConfig{
		Primary:   filepath.Join(dir, "primary.log"),
		Secondary: filepath.Join(dir, "secondary.log"),
		Candidate: filepath.Join(dir, "candidate.log"),
		Field:     "event",
	}
	for _, p := range c.paths() {
		appendFile(t, p, "")
	}
	return c
}

// logConfig는 요청마다 during이 로그 파일을 바꾸는 세 서버의 비교다. i는 paths의 순서다.
func logConfig(t *testing.T, logs LogConfig, during func(i int, path string)) Config {
	t.Helper()
	var urls [3]string
	for i, path := range logs.paths() {
		urls[i] = serve(t, func(w http.ResponseWriter, r *http.Request) {
			during(i, path)
			reply(`{}`)(w, r)
		})
	}
	c := config(urls[0], urls[1], urls[2])
	c.Repeat, c.Logs = 1, &logs
	return c
}

// writes는 요청마다 파일에 그 자리의 글을 덧붙인다.
func writes(t *testing.T, text [3]string) func(int, string) {
	return func(i int, path string) { appendFile(t, path, text[i]) }
}

func wantLogs(t *testing.T, r Report, v run.Verdict, reason run.Reason) *LogReport {
	t.Helper()
	if r.Logs == nil || r.Logs.Verdict != v || r.Logs.Reason != reason || r.Verdict != v || r.Reason != reason {
		t.Fatalf("report = %+v, logs = %+v, want %s %s", r, r.Logs, v, reason)
	}
	return r.Logs
}

func wantKinds(t *testing.T, l *LogReport, missing, added, noise []string) {
	t.Helper()
	if !slices.Equal(l.Missing, missing) || !slices.Equal(l.Added, added) || !slices.Equal(l.Noise, noise) {
		t.Fatalf("missing = %v, added = %v, noise = %v, want %v %v %v",
			l.Missing, l.Added, l.Noise, missing, added, noise)
	}
}

// demoServer는 로그를 path에 쓰는 데모 서비스다.
func demoServer(t *testing.T, path string, drop demo.LogKind, extra string) string {
	t.Helper()
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := f.Close(); err != nil {
			t.Error(err)
		}
	})
	h := demo.NewHandler(demo.Config{Version: "v1", Log: f, DropLog: drop})
	return serve(t, func(w http.ResponseWriter, r *http.Request) {
		if extra != "" {
			appendFile(t, path, line(extra))
		}
		h.ServeHTTP(w, r)
	})
}

func demoLogConfig(t *testing.T, drop demo.LogKind, extra [3]string) Config {
	t.Helper()
	logs := logFiles(t)
	c := config(
		demoServer(t, logs.Primary, "", extra[0]),
		demoServer(t, logs.Secondary, "", extra[1]),
		demoServer(t, logs.Candidate, drop, extra[2]))
	c.Requests, c.AllowWrites, c.Logs = demoRequests(t), true, &logs
	return c
}

func TestCompareDroppedLog(t *testing.T) {
	for _, kind := range demo.LogKinds() {
		t.Run(string(kind), func(t *testing.T) {
			r := compareRun(t, demoLogConfig(t, kind, [3]string{}))
			l := wantLogs(t, r, run.Fail, "")
			wantKinds(t, l, []string{string(kind)}, []string{}, []string{})
			// 응답은 그대로라 로그 비교만 실패한다.
			for _, q := range r.Requests {
				if q.Verdict != run.Pass {
					t.Errorf("%s: %+v", q.Name, q)
				}
			}
		})
	}
}

func TestCompareLogsSameVersion(t *testing.T) {
	for name, tc := range map[string]struct {
		extra        [3]string
		added, noise []string
	}{
		"same":      {[3]string{}, []string{}, []string{}},
		"primary":   {[3]string{"tick", "", ""}, []string{}, []string{"tick"}},
		"secondary": {[3]string{"", "tick", ""}, []string{}, []string{"tick"}},
		"one_side":  {[3]string{"tick", "", "tick"}, []string{}, []string{"tick"}},
		"candidate": {[3]string{"", "", "tick"}, []string{"tick"}, []string{}},
	} {
		t.Run(name, func(t *testing.T) {
			r := compareRun(t, demoLogConfig(t, "", tc.extra))
			l := wantLogs(t, r, run.Pass, "")
			wantKinds(t, l, []string{}, tc.added, tc.noise)
			if l.Unparsed != (LogCounts{}) || l.Field != "event" {
				t.Fatalf("logs = %+v", l)
			}
		})
	}
}

func TestLogsEmpty(t *testing.T) {
	a := line("a")
	for name, text := range map[string][3]string{
		"primary":      {"", a, a},
		"secondary":    {a, "", a},
		"candidate":    {a, a, ""},
		"all_unparsed": {a, a, "plain text\n"},
	} {
		t.Run(name, func(t *testing.T) {
			logs := logFiles(t)
			wantLogs(t, compareRun(t, logConfig(t, logs, writes(t, text))), run.Undecidable, run.LogEmpty)
		})
	}
}

func TestLogsUnparsed(t *testing.T) {
	a := line("a")
	bad := "x\n\n[1]\nnull\n{}\n" + `{"event":1}` + "\n" + `{"event":null}` + "\n" + line("") +
		line("has space") + line(strings.Repeat("k", 101)) + line("::error::x y")
	logs := logFiles(t)
	longest := line(strings.Repeat("k", 100))
	r := compareRun(t, logConfig(t, logs, writes(t, [3]string{a + longest, a + bad + longest, a + bad + bad + longest})))
	l := wantLogs(t, r, run.Pass, "")
	wantKinds(t, l, []string{}, []string{}, []string{})
	if l.Unparsed != (LogCounts{Secondary: 11, Candidate: 22}) {
		t.Fatalf("unparsed = %+v", l.Unparsed)
	}
}

func TestLogsField(t *testing.T) {
	logs := logFiles(t)
	logs.Field = "msg"
	a, b := `{"msg":"a","event":"same"}`+"\n", `{"msg":"b","event":"same"}`+"\n"
	r := compareRun(t, logConfig(t, logs, writes(t, [3]string{a + b, a + b, a})))
	wantKinds(t, wantLogs(t, r, run.Fail, ""), []string{"b"}, []string{}, []string{})
}

func TestLogsIgnoreEarlierLines(t *testing.T) {
	logs := logFiles(t)
	appendFile(t, logs.Primary, line("old"))
	appendFile(t, logs.Secondary, line("old"))
	a := line("a")
	r := compareRun(t, logConfig(t, logs, writes(t, [3]string{a, a, a})))
	wantKinds(t, wantLogs(t, r, run.Pass, ""), []string{}, []string{}, []string{})
}

func TestLogsPartialLine(t *testing.T) {
	logs := logFiles(t)
	a := line("a")
	half := a + `{"event":"half"}`
	r := compareRun(t, logConfig(t, logs, writes(t, [3]string{half, half, a})))
	l := wantLogs(t, r, run.Pass, "")
	wantKinds(t, l, []string{}, []string{}, []string{})
	if l.Unparsed != (LogCounts{}) {
		t.Fatalf("unparsed = %+v", l.Unparsed)
	}
}

// 마지막 요청 뒤에 쓰는 로그는 Settle 안에 읽는다.
func TestLogsSettle(t *testing.T) {
	logs := logFiles(t)
	logs.Settle = time.Second
	a := line("a")
	done := make(chan struct{})
	r := compareRun(t, logConfig(t, logs, func(i int, path string) {
		if i != 2 {
			appendFile(t, path, a)
			return
		}
		go func() {
			defer close(done)
			time.Sleep(100 * time.Millisecond)
			appendFile(t, path, a)
		}()
	}))
	<-done
	wantLogs(t, r, run.Pass, "")
}

func TestLogsRotated(t *testing.T) {
	a := line("a")
	for name, rotate := range map[string]func(t *testing.T, path string){
		// copytruncate 뒤에 시작 위치보다 크게 다시 쓴 파일.
		"rewritten": func(t *testing.T, path string) {
			if err := os.Truncate(path, 0); err != nil {
				t.Error(err)
			}
			appendFile(t, path, strings.Repeat(line("b"), 100))
		},
		"truncated": func(t *testing.T, path string) {
			if err := os.Truncate(path, 0); err != nil {
				t.Error(err)
			}
		},
		// 새 파일이 이전 위치보다 커도 교체로 본다.
		"replaced": func(t *testing.T, path string) {
			appendFile(t, path+".new", strings.Repeat(a, 100))
			if err := os.Rename(path+".new", path); err != nil {
				t.Error(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			logs := logFiles(t)
			appendFile(t, logs.Candidate, strings.Repeat(a, 10))
			r := compareRun(t, logConfig(t, logs, func(i int, path string) {
				if i == 2 {
					rotate(t, path)
				} else {
					appendFile(t, path, a)
				}
			}))
			wantLogs(t, r, run.Undecidable, run.LogRotated)
		})
	}
}

// 시작 위치 앞의 끝부분만 비교하므로 큰 파일에 덧붙인 것은 교체가 아니다.
func TestLogsLargeEarlierFile(t *testing.T) {
	a := line("a")
	logs := logFiles(t)
	for _, p := range logs.paths() {
		appendFile(t, p, strings.Repeat(a, markTail))
	}
	r := compareRun(t, logConfig(t, logs, writes(t, [3]string{a, a, a})))
	wantLogs(t, r, run.Pass, "")
}

func TestLogsKindLimit(t *testing.T) {
	kinds := func(n int) string {
		var b strings.Builder
		for i := range n {
			b.WriteString(line(fmt.Sprint("k", i)))
		}
		return b.String()
	}
	for name, tc := range map[string]struct {
		count   int
		verdict run.Verdict
		reason  run.Reason
	}{
		"at_limit":   {maxLogKinds, run.Pass, ""},
		"over_limit": {maxLogKinds + 1, run.Undecidable, run.LogLimit},
	} {
		t.Run(name, func(t *testing.T) {
			text := kinds(tc.count)
			r := compareRun(t, logConfig(t, logFiles(t), writes(t, [3]string{text, text, text})))
			wantLogs(t, r, tc.verdict, tc.reason)
		})
	}
}

func TestLogsByteLimit(t *testing.T) {
	a := line("a")
	for name, tc := range map[string]struct {
		size    int64
		verdict run.Verdict
		reason  run.Reason
	}{
		"at_limit":   {maxLogBytes, run.Pass, ""},
		"over_limit": {maxLogBytes + 1, run.Undecidable, run.LogLimit},
	} {
		t.Run(name, func(t *testing.T) {
			r := compareRun(t, logConfig(t, logFiles(t), func(i int, path string) {
				appendFile(t, path, a)
				// 나머지는 줄바꿈이 없는 빈 바이트로 늘린다.
				if i == 2 {
					if err := os.Truncate(path, tc.size); err != nil {
						t.Error(err)
					}
				}
			}))
			wantLogs(t, r, tc.verdict, tc.reason)
		})
	}
}

func TestLogsUnreadableAtStart(t *testing.T) {
	for name, path := range map[string]string{
		"missing":   filepath.Join(t.TempDir(), "none"),
		"directory": t.TempDir(),
	} {
		t.Run(name, func(t *testing.T) {
			logs := logFiles(t)
			logs.Secondary = path
			var sent atomic.Int64
			r := compareRun(t, logConfig(t, logs, func(int, string) { sent.Add(1) }))
			wantLogs(t, r, run.Undecidable, run.LogUnreadable)
			if sent.Load() != 0 || r.Requests == nil || len(r.Requests) != 0 || r.FinishedAt.IsZero() {
				t.Fatalf("sent = %d, report = %+v", sent.Load(), r)
			}
		})
	}
}

func TestLogsRemovedDuringRequests(t *testing.T) {
	a := line("a")
	r := compareRun(t, logConfig(t, logFiles(t), func(i int, path string) {
		if i != 2 {
			appendFile(t, path, a)
		} else if err := os.Remove(path); err != nil {
			t.Error(err)
		}
	}))
	wantLogs(t, r, run.Undecidable, run.LogUnreadable)
}

// 확인한 실패는 다른 쪽의 판정 불가보다 앞선다.
func TestLogsCombinedVerdict(t *testing.T) {
	a, b := line("a"), line("b")
	t.Run("response_fail_logs_undecidable", func(t *testing.T) {
		c := logConfig(t, logFiles(t), func(int, string) {})
		c.Candidate = serve(t, reply(`{"x":1}`))
		r := compareRun(t, c)
		if r.Verdict != run.Fail || r.Reason != "" || r.Logs.Reason != run.LogEmpty {
			t.Fatalf("report = %+v, logs = %+v", r, r.Logs)
		}
	})
	t.Run("response_undecidable_logs_fail", func(t *testing.T) {
		c := logConfig(t, logFiles(t), writes(t, [3]string{a + b, a + b, a}))
		// status가 기존 둘 사이에서 달라 응답 비교는 판정 불가다.
		c.Secondary = serve(t, func(w http.ResponseWriter, _ *http.Request) {
			appendFile(t, c.Logs.Secondary, a+b)
			w.WriteHeader(http.StatusAccepted)
		})
		r := compareRun(t, c)
		if only(t, r).Reason != run.BaselineNoisy || r.Verdict != run.Fail || r.Reason != "" {
			t.Fatalf("report = %+v, logs = %+v", r, r.Logs)
		}
	})
}

func TestLogsInterrupted(t *testing.T) {
	a := line("a")
	for name, tc := range map[string]struct {
		cancel bool
		reason run.Reason
	}{
		"timeout":   {false, run.Timeout},
		"cancelled": {true, run.Cancelled},
	} {
		t.Run(name, func(t *testing.T) {
			logs := logFiles(t)
			logs.Settle = maxSettle
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			c := logConfig(t, logs, func(i int, path string) {
				appendFile(t, path, a)
				// 마지막 요청(secondary)의 응답을 받은 뒤의 대기 중에 끊는다.
				if i == 1 && tc.cancel {
					time.AfterFunc(200*time.Millisecond, cancel)
				}
			})
			if !tc.cancel {
				c.Timeout = 500 * time.Millisecond
			}
			start := time.Now()
			r, err := Run(ctx, c)
			if err != nil {
				t.Fatal(err)
			}
			if took := time.Since(start); took > 10*time.Second {
				t.Fatalf("대기를 끊지 않음: %s", took)
			}
			wantLogs(t, r, run.Undecidable, tc.reason)
			if only(t, r).Verdict != run.Pass {
				t.Fatalf("requests = %+v", r.Requests)
			}
		})
	}
}

func TestLogsRejectInput(t *testing.T) {
	var sent atomic.Int64
	s := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { sent.Add(1) }))
	t.Cleanup(s.Close)
	link := func(t *testing.T, make func(old, new string) error, old string) string {
		t.Helper()
		path := filepath.Join(t.TempDir(), "link")
		if err := make(old, path); err != nil {
			t.Fatal(err)
		}
		return path
	}
	for name, change := range map[string]func(*testing.T, *LogConfig){
		"no_primary":   func(_ *testing.T, c *LogConfig) { c.Primary = "" },
		"no_secondary": func(_ *testing.T, c *LogConfig) { c.Secondary = "" },
		"no_candidate": func(_ *testing.T, c *LogConfig) { c.Candidate = "" },
		"same_path":    func(_ *testing.T, c *LogConfig) { c.Candidate = c.Primary },
		"same_missing": func(_ *testing.T, c *LogConfig) { c.Primary, c.Candidate = "none", "./none" },
		"symlink":      func(t *testing.T, c *LogConfig) { c.Candidate = link(t, os.Symlink, c.Secondary) },
		"hardlink":     func(t *testing.T, c *LogConfig) { c.Secondary = link(t, os.Link, c.Primary) },
		"field":        func(_ *testing.T, c *LogConfig) { c.Field = "" },
		"settle_under": func(_ *testing.T, c *LogConfig) { c.Settle = -1 },
		"settle_over":  func(_ *testing.T, c *LogConfig) { c.Settle = maxSettle + 1 },
	} {
		t.Run(name, func(t *testing.T) {
			logs := logFiles(t)
			change(t, &logs)
			c := config(serve(t, reply(`{}`)), serve(t, reply(`{}`)), s.URL)
			c.Logs = &logs
			if _, err := Run(context.Background(), c); !errors.Is(err, run.ErrInput) {
				t.Fatalf("err = %v", err)
			}
		})
	}
	if sent.Load() != 0 {
		t.Fatalf("보낸 요청 = %d", sent.Load())
	}
}
