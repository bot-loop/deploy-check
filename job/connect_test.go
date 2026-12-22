package job

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"k8s.io/client-go/rest"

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

func stubInCluster(t *testing.T, config *rest.Config, err error) {
	t.Helper()
	original := inClusterConfig
	inClusterConfig = func() (*rest.Config, error) { return config, err }
	t.Cleanup(func() { inClusterConfig = original })
}

func TestRestConfigInClusterRejectsFlags(t *testing.T) {
	stubInCluster(t, &rest.Config{}, nil)
	for name, args := range map[string][2]string{
		"kubeconfig": {writeKubeconfig(t), ""},
		"context":    {"", "named"},
	} {
		t.Run(name, func(t *testing.T) {
			if config, err := restConfig(args[0], args[1]); err == nil || config != nil {
				t.Errorf("config = %v, err = %v", config, err)
			}
		})
	}
	if _, err := restConfig("", ""); err != nil {
		t.Errorf("err = %v", err)
	}
}

// 클러스터 안인지 확인하지 못한 오류는 kubeconfig로 넘어가지 않는다.
func TestRestConfigInClusterError(t *testing.T) {
	broken := errors.New("token unreadable")
	stubInCluster(t, nil, broken)
	if config, err := restConfig(writeKubeconfig(t), "named"); !errors.Is(err, broken) || config != nil {
		t.Errorf("config = %v, err = %v", config, err)
	}
}
