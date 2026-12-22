package suite

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"regexp"

	"go.yaml.in/yaml/v4"
)

const metaFile = "meta.yaml"

// Meta는 meta.yaml의 내용이다.
type Meta struct {
	Service        string `yaml:"service"`         // 디렉터리 이름과 같아야 함
	Owner          string `yaml:"owner"`           // 담당 팀
	ExpectedSource string `yaml:"expected_source"` // v0.1은 human만 허용
}

var ownerPattern = regexp.MustCompile(`^[a-z0-9-]{3,40}$`)

// parseMeta는 모르는 필드, 중복 키, 둘 이상의 문서를 거부한다.
func parseMeta(data []byte, service string) (Meta, error) {
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	var m Meta
	if err := dec.Decode(&m); err != nil {
		return Meta{}, err
	}
	var rest any
	if err := dec.Decode(&rest); !errors.Is(err, io.EOF) {
		return Meta{}, errors.New("YAML 문서는 하나여야 함")
	}
	switch {
	case m.Service != service:
		return m, fmt.Errorf("service %q가 디렉터리 이름 %q와 다름", m.Service, service)
	case !ownerPattern.MatchString(m.Owner):
		return m, fmt.Errorf("owner %q는 소문자·숫자·하이픈 3~40자여야 함", m.Owner)
	case m.ExpectedSource != "human":
		return m, fmt.Errorf("expected_source %q는 허용하지 않음. human만 허용", m.ExpectedSource)
	}
	return m, nil
}
