package targets

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v4"
)

var (
	// OCI 태그 문법.
	tagPattern    = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._-]{0,127}$`)
	digestPattern = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
	indexPattern  = regexp.MustCompile(`^(0|[1-9][0-9]*)$`)
)

// VersionRule은 설정 파일에서 버전을 읽는 위치다. KustomizeImage와 Pointer 가운데 하나를 쓴다.
type VersionRule struct {
	KustomizeImage string `yaml:"kustomize_image"`
	Pointer        string `yaml:"pointer"` // RFC 6901
	DigestPointer  string `yaml:"digest_pointer"`
}

func (v VersionRule) check() error {
	if (v.KustomizeImage == "") == (v.Pointer == "") {
		return errors.New("version에는 kustomize_image와 pointer 가운데 하나가 필요함")
	}
	if v.DigestPointer != "" && v.Pointer == "" {
		return errors.New("digest_pointer는 pointer와 함께 씀")
	}
	for _, p := range []string{v.Pointer, v.DigestPointer} {
		if p != "" && !strings.HasPrefix(p, "/") {
			return fmt.Errorf("pointer %q는 /로 시작해야 함", p)
		}
	}
	return nil
}

// Version은 설정 파일에서 읽은 이미지 버전이다. 둘 가운데 하나는 있다.
type Version struct{ Tag, Digest string }

// Target은 확인 실행의 target_version이다. 태그가 없으면 다이제스트를 쓴다.
func (v Version) Target() string {
	if v.Tag != "" {
		return v.Tag
	}
	return v.Digest
}

// Version은 설정 파일 내용에서 s의 버전을 읽는다.
func (s Service) Version(file []byte) (Version, error) {
	root, err := document(file)
	if err != nil {
		return Version{}, err
	}
	var tag, digest *yaml.Node
	if s.Extract.KustomizeImage != "" {
		tag, digest, err = kustomizeImage(root, s.Extract.KustomizeImage)
	} else {
		if tag, err = pointer(root, s.Extract.Pointer); err == nil && s.Extract.DigestPointer != "" {
			digest, err = pointer(root, s.Extract.DigestPointer)
		}
	}
	if err != nil {
		return Version{}, err
	}
	var v Version
	if v.Tag, err = text("태그", tag, tagPattern); err != nil {
		return Version{}, err
	}
	if v.Digest, err = text("다이제스트", digest, digestPattern); err != nil {
		return Version{}, err
	}
	if v.Target() == "" {
		return Version{}, errors.New("태그와 다이제스트가 모두 없음")
	}
	return v, nil
}

// document는 YAML 문서 하나의 최상위 노드를 돌려준다.
func document(data []byte) (*yaml.Node, error) {
	var doc yaml.Node
	dec := yaml.NewDecoder(bytes.NewReader(data))
	if err := dec.Decode(&doc); err != nil {
		return nil, fmt.Errorf("YAML 해석: %w", err)
	}
	if err := dec.Decode(new(yaml.Node)); !errors.Is(err, io.EOF) {
		return nil, errors.New("YAML 문서는 하나여야 함")
	}
	if len(doc.Content) != 1 {
		return nil, errors.New("YAML 문서가 비어 있음")
	}
	return doc.Content[0], nil
}

func resolve(n *yaml.Node) *yaml.Node {
	if n != nil && n.Kind == yaml.AliasNode {
		return n.Alias
	}
	return n
}

// child는 매핑의 key 값을 돌려준다. 없으면 nil이다. 같은 key가 둘이면 어느 값이 배포되는지 알 수 없어 오류다.
func child(n *yaml.Node, key string) (*yaml.Node, error) {
	if n = resolve(n); n == nil || n.Kind != yaml.MappingNode {
		return nil, nil
	}
	var found *yaml.Node
	for i := 0; i+1 < len(n.Content); i += 2 {
		if resolve(n.Content[i]).Value != key {
			continue
		}
		if found != nil {
			return nil, fmt.Errorf("key %q가 두 번 나옴", key)
		}
		found = n.Content[i+1]
	}
	return resolve(found), nil
}

// pointer는 RFC 6901 JSON Pointer의 위치를 돌려준다. 없으면 nil이다.
func pointer(n *yaml.Node, p string) (_ *yaml.Node, err error) {
	unescape := strings.NewReplacer("~1", "/", "~0", "~")
	for _, token := range strings.Split(p, "/")[1:] {
		token = unescape.Replace(token)
		if n = resolve(n); n != nil && n.Kind == yaml.SequenceNode {
			i, err := strconv.Atoi(token)
			if !indexPattern.MatchString(token) || err != nil || i >= len(n.Content) {
				return nil, nil
			}
			n = n.Content[i]
		} else if n, err = child(n, token); err != nil {
			return nil, err
		}
	}
	return resolve(n), nil
}

// kustomizeImage는 images[]에서 name이 같은 항목 하나의 newTag와 digest를 돌려준다.
func kustomizeImage(root *yaml.Node, name string) (tag, digest *yaml.Node, err error) {
	images, err := child(root, "images")
	if err != nil {
		return nil, nil, err
	}
	var matched []*yaml.Node
	if images != nil && images.Kind == yaml.SequenceNode {
		for _, item := range images.Content {
			got, err := child(item, "name")
			if err != nil {
				return nil, nil, err
			}
			if got != nil && got.Value == name {
				matched = append(matched, item)
			}
		}
	}
	if len(matched) != 1 {
		return nil, nil, fmt.Errorf("images에서 name이 %q인 항목이 %d개", name, len(matched))
	}
	if tag, err = child(matched[0], "newTag"); err != nil {
		return nil, nil, err
	}
	digest, err = child(matched[0], "digest")
	return tag, digest, err
}

// text는 문자열 노드의 값을 읽는다. n이 nil이면 빈 값이다.
func text(what string, n *yaml.Node, pattern *regexp.Regexp) (string, error) {
	if n == nil {
		return "", nil
	}
	// 따옴표가 없는 1.10은 실수 1.1로, 0123456은 8진수로 읽힌다.
	if n.Kind != yaml.ScalarNode || n.ShortTag() != "!!str" {
		return "", fmt.Errorf("%s가 문자열이 아님(%d번째 줄). 따옴표로 적어야 함", what, n.Line)
	}
	if !pattern.MatchString(n.Value) {
		return "", fmt.Errorf("%s %q의 형식이 틀림", what, n.Value)
	}
	return n.Value, nil
}
