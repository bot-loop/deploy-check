package main

import (
	"bufio"
	"bytes"
	"context"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"
)

func env(mutation string) func(string) string {
	return func(key string) string {
		if key == "DEMO_MUTATION" {
			return mutation
		}
		return ""
	}
}

// runStopped는 이미 끝난 context로 실행한다. 거부해야 할 입력이 통과해도 바로 종료한다.
func runStopped(mutation string, args ...string) (code int, stdout, stderr string) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var out, errOut bytes.Buffer
	code = run(ctx, args, env(mutation), &out, &errOut)
	return code, out.String(), errOut.String()
}

func TestRunRejectsUnknownMutation(t *testing.T) {
	code, stdout, stderr := runStopped("no-such", "--addr", "127.0.0.1:0", "--version", "v1")
	if code != 2 || stdout != "" {
		t.Errorf("code = %d, stdout = %q, want 2 and no server", code, stdout)
	}
	if !strings.Contains(stderr, "status-items") {
		t.Errorf("stderr does not list available names: %q", stderr)
	}
}

func TestRunRejectsBadArguments(t *testing.T) {
	tests := map[string][]string{
		"no addr":        {"--version", "v1"},
		"no version":     {"--addr", "127.0.0.1:0"},
		"all interfaces": {"--addr", "0.0.0.0:0", "--version", "v1"},
		"extra argument": {"--addr", "127.0.0.1:0", "--version", "v1", "x"},
		"unknown flag":   {"--addr", "127.0.0.1:0", "--version", "v1", "--x"},
	}
	for name, args := range tests {
		t.Run(name, func(t *testing.T) {
			if code, stdout, _ := runStopped("", args...); code != 2 || stdout != "" {
				t.Errorf("code = %d, stdout = %q, want 2 and no server", code, stdout)
			}
		})
	}
}

func TestRunPortInUse(t *testing.T) {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := ln.Close(); err != nil {
			t.Error(err)
		}
	}()
	code, stdout, stderr := runStopped("", "--addr", ln.Addr().String(), "--version", "v1")
	if code != 1 || stdout != "" || !strings.Contains(stderr, "address already in use") {
		t.Errorf("code = %d, stdout = %q, stderr = %q", code, stdout, stderr)
	}
}

func TestRunServesAndStops(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	r, w := io.Pipe()
	var stderr bytes.Buffer
	done := make(chan int, 1)
	go func() {
		code := run(ctx, []string{"--addr", "127.0.0.1:0", "--version", "v9"}, env("status-health"), w, &stderr)
		_ = w.Close()
		done <- code
	}()

	line, err := bufio.NewReader(r).ReadString('\n')
	if err != nil {
		t.Fatalf("read first line: %v (stderr %q)", err, stderr.String())
	}
	addr, ok := strings.CutPrefix(strings.TrimSpace(line), "listening ")
	if !ok || !strings.HasPrefix(addr, "127.0.0.1:") || addr == "127.0.0.1:0" {
		t.Fatalf("first line = %q", line)
	}
	client := &http.Client{Timeout: 5 * time.Second}
	res, err := client.Get("http://" + addr + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	if err := res.Body.Close(); err != nil {
		t.Fatal(err)
	}
	if res.StatusCode != 500 || res.Header.Get("X-Demo-Version") != "v9" {
		t.Errorf("status = %d, version = %q", res.StatusCode, res.Header.Get("X-Demo-Version"))
	}
	client.CloseIdleConnections()

	cancel()
	select {
	case code := <-done:
		if code != 0 {
			t.Errorf("code = %d, stderr = %q", code, stderr.String())
		}
	case <-time.After(10 * time.Second):
		t.Fatal("server did not stop")
	}
}

func TestRunDatabaseUnavailable(t *testing.T) {
	// 접속 확인이 없으면 서버가 뜬 채 상한까지 남는다.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	getenv := func(key string) string {
		if key == "DATABASE_URL" {
			return "postgres://dc_run@127.0.0.1:1/none?sslmode=disable"
		}
		return ""
	}
	var out, errOut bytes.Buffer
	code := run(ctx, []string{"--addr", "127.0.0.1:0", "--version", "v1"}, getenv, &out, &errOut)
	if code != 1 || out.Len() != 0 {
		t.Errorf("code = %d, stdout = %q, stderr = %q, want 1 and no server", code, out.String(), errOut.String())
	}
}

func TestRunPodIP(t *testing.T) {
	for name, tc := range map[string]struct{ podIP, addr string }{
		"unspecified":    {"0.0.0.0", "0.0.0.0:0"},
		"different_host": {"10.0.0.1", "10.0.0.2:0"},
		"not_set":        {"", "10.0.0.1:0"},
		"loopback":       {"127.0.0.2", "127.0.0.2:0"},
		"multicast":      {"224.0.0.1", "224.0.0.1:0"},
		"ipv6":           {"fd00::1", "[fd00::1]:0"},
		"not_an_ip":      {"localhost", "localhost:0"},
		"bad_port":       {"10.0.0.1", "10.0.0.1:x"},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			var out, errOut bytes.Buffer
			getenv := func(key string) string {
				if key == "POD_IP" {
					return tc.podIP
				}
				return ""
			}
			code := run(ctx, []string{"--addr", tc.addr, "--version", "v1"}, getenv, &out, &errOut)
			if code != 2 || out.Len() != 0 {
				t.Errorf("code = %d, stdout = %q, stderr = %q, want 2 and no server", code, out.String(), errOut.String())
			}
		})
	}
	// Pod의 주소는 이 환경에 없어 listen하지 않고 검사만 본다.
	for _, addr := range []string{"10.0.0.1:8080", "127.0.0.1:8080"} {
		if err := checkAddr(addr, "10.0.0.1"); err != nil {
			t.Errorf("checkAddr(%s): %v", addr, err)
		}
	}
}
