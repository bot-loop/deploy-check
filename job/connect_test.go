package job

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/bot-loop/deploy-check/run"
)

const kubeconfig = `apiVersion: v1
kind: Config
current-context: current
clusters:
- {name: a, cluster: {server: "https://127.0.0.1:1"}}
- {name: b, cluster: {server: "https://127.0.0.1:2"}}
contexts:
- {name: current, context: {cluster: a, user: u}}
- {name: named, context: {cluster: b, user: u}}
users:
- {name: u, user: {token: x}}
`

func writeKubeconfig(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config")
	if err := os.WriteFile(path, []byte(kubeconfig), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestConnectUsesNamedContext(t *testing.T) {
	t.Setenv("KUBERNETES_SERVICE_HOST", "")
	config, err := restConfig(writeKubeconfig(t), "named")
	if err != nil {
		t.Fatal(err)
	}
	if config.Host != "https://127.0.0.1:2" {
		t.Errorf("host = %s", config.Host)
	}
}

func TestConnectRejects(t *testing.T) {
	t.Setenv("KUBERNETES_SERVICE_HOST", "")
	path := writeKubeconfig(t)
	for name, args := range map[string][2]string{
		"no_context":      {path, ""},
		"unknown_context": {path, "nope"},
		"unreadable":      {path + ".none", "named"},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := Connect(args[0], args[1]); !errors.Is(err, run.ErrInput) {
				t.Errorf("err = %v", err)
			}
		})
	}
}

// 클러스터 안에서는 context를 받지 않는다. ServiceAccount 파일이 없는 이 환경에서는 어느 쪽이든 거부된다.
func TestConnectInCluster(t *testing.T) {
	t.Setenv("KUBERNETES_SERVICE_HOST", "127.0.0.1")
	t.Setenv("KUBERNETES_SERVICE_PORT", "1")
	if _, err := Connect("", "named"); !errors.Is(err, run.ErrInput) {
		t.Errorf("err = %v", err)
	}
}
