// Package deploy는 확인 Job과 권한 매니페스트의 원본을 담는다.
package deploy

import (
	_ "embed"

	"sigs.k8s.io/yaml"
)

var (
	//go:embed job.yaml
	JobTemplate []byte
	//go:embed rbac.yaml
	RBAC []byte
)

// Decode는 YAML 문서 하나를 into에 읽는다. 모르는 필드와 중복 키는 오류다.
func Decode(data []byte, into any) error {
	return yaml.UnmarshalStrict(data, into)
}
