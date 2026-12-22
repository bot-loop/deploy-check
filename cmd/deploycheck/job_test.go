package main

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func invokeJob(args ...string) call {
	var stdout, stderr bytes.Buffer
	code := dispatch(context.Background(), append([]string{"job"}, args...), &stdout, &stderr)
	return call{code, stdout.String(), stderr.String()}
}

// jobServer는 Job 생성을 거부하는 API 서버와 그 kubeconfig를 만든다.
func jobServer(t *testing.T, requests *int) string {
	t.Helper()
	return kubeServer(t, func(w http.ResponseWriter, _ *http.Request) {
		*requests++
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"kind":"Status","apiVersion":"v1","status":"Failure","reason":"Forbidden","message":"denied","code":403}`))
	})
}

// kubeServer는 handler를 API 서버로 띄우고 context "c"가 그 서버인 kubeconfig 경로를 돌려준다.
func kubeServer(t *testing.T, handler http.HandlerFunc) string {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	path := filepath.Join(t.TempDir(), "kubeconfig")
	config := "apiVersion: v1\nkind: Config\ncurrent-context: c\nclusters:\n- {name: c, cluster: {server: \"" + srv.URL +
		"\"}}\ncontexts:\n- {name: c, context: {cluster: c, user: u}}\nusers:\n- {name: u, user: {token: x}}\n"
	if err := os.WriteFile(path, []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func jobArgs(kubeconfig, out string) []string {
	return []string{
		"--service", "demo", "--version", "v2", "--image", "deploy-check:ci", "--target", "http://demo.demo.svc:8080",
		"--version-path", "/healthz", "--version-header", "X-Demo-Version",
		"--bot-version", "0.2.0", "--trigger", "human", "--data-scope", "internal",
		"--kubeconfig", kubeconfig, "--out", out,
	}
}

func TestJobCommandRequiresContext(t *testing.T) {
	t.Setenv("KUBERNETES_SERVICE_HOST", "")
	requests := 0
	kubeconfig := jobServer(t, &requests)
	got := invokeJob(jobArgs(kubeconfig, t.TempDir())...)
	if got.code != 2 || requests != 0 || !strings.Contains(got.stderr, "--context") {
		t.Errorf("code = %d, requests = %d, stderr = %q", got.code, requests, got.stderr)
	}
}

func TestJobCommandRecordsFailedCreate(t *testing.T) {
	t.Setenv("KUBERNETES_SERVICE_HOST", "")
	requests := 0
	kubeconfig := jobServer(t, &requests)
	out := t.TempDir()
	got := invokeJob(append(jobArgs(kubeconfig, out), "--context", "c")...)
	if got.code != 3 || requests != 1 || !strings.Contains(got.stdout, "job_create") {
		t.Fatalf("code = %d, requests = %d, stdout = %q, stderr = %q", got.code, requests, got.stdout, got.stderr)
	}
	if result := readResult(t, out); !strings.Contains(result, `"reason": "job_create"`) {
		t.Errorf("result = %s", result)
	}
	span := readSpans(t, out)[0]
	for _, want := range []string{`"bot.task_key":"demo@v2"`, `"bot.deploy_check.reason":"job_create"`, `"bot.deploy_check.run_id":"`} {
		if !strings.Contains(span, want) {
			t.Errorf("span = %s, want %s", span, want)
		}
	}
}

func TestJobCommandRejectsInput(t *testing.T) {
	t.Setenv("KUBERNETES_SERVICE_HOST", "")
	requests := 0
	kubeconfig := jobServer(t, &requests)
	for name, extra := range map[string][]string{
		"no_image":      {"--image", ""},
		"latest":        {"--image", "deploy-check:latest"},
		"customer_data": {"--data-scope", "customer"},
		"no_path":       {"--version-path", ""},
		"extra":         {"x"},
		"kubeconfig":    {"--kubeconfig", kubeconfig + ".none"},
	} {
		t.Run(name, func(t *testing.T) {
			out := t.TempDir()
			if err := os.WriteFile(filepath.Join(out, "result.json"), []byte("{}"), 0o600); err != nil {
				t.Fatal(err)
			}
			args := append(append(jobArgs(kubeconfig, out), "--context", "c"), extra...)
			if got := invokeJob(args...); got.code != 2 || requests != 0 {
				t.Errorf("code = %d, requests = %d, stderr = %q", got.code, requests, got.stderr)
			}
			// 위치 인자 오류는 run처럼 결과를 지우기 전에 끝난다.
			if _, err := os.Stat(filepath.Join(out, "result.json")); !os.IsNotExist(err) && name != "extra" {
				t.Errorf("이전 result.json이 남음: %v", err)
			}
		})
	}
}
