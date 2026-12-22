package job

import (
	"errors"
	"fmt"

	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"

	"github.com/bot-loop/deploy-check/run"
)

// Connect는 kubeconfig의 context나 Pod의 ServiceAccount로 클라이언트를 만든다.
// 클러스터 밖에서는 contextName이 필수고, 안에서는 kubeconfig와 contextName을 받지 않는다.
func Connect(kubeconfig, contextName string) (kubernetes.Interface, error) {
	config, err := restConfig(kubeconfig, contextName)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", run.ErrInput, err)
	}
	return kubernetes.NewForConfig(config)
}

// inClusterConfig는 테스트가 바꾼다. ServiceAccount 파일 경로가 고정이라 클러스터 밖에서는 성공시킬 수 없다.
var inClusterConfig = rest.InClusterConfig

func restConfig(kubeconfig, contextName string) (*rest.Config, error) {
	config, err := inClusterConfig()
	switch {
	case err == nil:
		if kubeconfig != "" || contextName != "" {
			return nil, errors.New("클러스터 안에서는 --kubeconfig와 --context를 쓰지 않음")
		}
		return config, nil
	case !errors.Is(err, rest.ErrNotInCluster):
		return nil, err
	case contextName == "":
		// 현재 context를 그대로 쓰면 다른 클러스터에 Job을 만들 수 있다.
		return nil, errors.New("클러스터 밖에서는 --context가 필요함")
	}
	rules := clientcmd.NewDefaultClientConfigLoadingRules()
	rules.ExplicitPath = kubeconfig
	return clientcmd.NewNonInteractiveDeferredLoadingClientConfig(rules,
		&clientcmd.ConfigOverrides{CurrentContext: contextName}).ClientConfig()
}
