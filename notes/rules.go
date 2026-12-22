package notes

import (
	"bytes"
	"crypto/sha256"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strings"

	"go.yaml.in/yaml/v4"
)

//go:embed rules.yaml
var defaultRules []byte

// Rules는 분류 규칙 파일의 내용이다.
type Rules struct {
	SchemaVersion int           `yaml:"schema_version"`
	Sections      []SectionRule `yaml:"sections"` // 출력 순서
	Breaking      string        `yaml:"breaking"` // 호환이 깨지는 변경의 절
	Fallback      string        `yaml:"fallback"` // 어느 규칙에도 맞지 않는 PR의 절
	Labels        []LabelRule   `yaml:"labels"`   // 위에서부터 먼저 맞는 것
	// Types는 Conventional Commits의 type에서 절을 정한다.
	Types map[string]string `yaml:"types"`
	// Digest는 규칙 파일 내용의 "sha256:<hex>"다.
	Digest string `yaml:"-"`
}

// SectionRule은 노트의 절 하나다.
type SectionRule struct {
	ID    string `yaml:"id"`
	Title string `yaml:"title"`
}

// LabelRule은 PR 라벨 하나가 들어갈 절이다.
type LabelRule struct {
	Label   string `yaml:"label"`
	Section string `yaml:"section"`
}

// LoadRules는 path의 규칙 파일을 읽고 검사한다. path가 ""이면 실행 파일에 넣은 기본 규칙이다.
func LoadRules(path string) (Rules, error) {
	data, name := defaultRules, "rules.yaml"
	if path != "" {
		var err error
		if data, err = os.ReadFile(path); err != nil {
			return Rules{}, err
		}
		name = path
	}
	var r Rules
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&r); err != nil {
		return Rules{}, fmt.Errorf("%s: %w", name, err)
	}
	if err := dec.Decode(new(any)); !errors.Is(err, io.EOF) {
		return Rules{}, fmt.Errorf("%s: YAML 문서는 하나여야 함", name)
	}
	if err := r.check(); err != nil {
		return Rules{}, fmt.Errorf("%s: %w", name, err)
	}
	r.Digest = fmt.Sprintf("sha256:%x", sha256.Sum256(data))
	return r, nil
}

func (r *Rules) check() error {
	if r.SchemaVersion != schemaVersion {
		return fmt.Errorf("schema_version은 %d이어야 함", schemaVersion)
	}
	ids := map[string]bool{}
	for _, s := range r.Sections {
		if s.ID == "" || s.Title == "" {
			return errors.New("sections의 id와 title은 비울 수 없음")
		}
		if ids[s.ID] {
			return fmt.Errorf("절 id %q가 겹침", s.ID)
		}
		ids[s.ID] = true
	}
	known := func(field, id string) error {
		if !ids[id] {
			return fmt.Errorf("%s의 절 %q가 sections에 없음", field, id)
		}
		return nil
	}
	errs := []error{known("breaking", r.Breaking), known("fallback", r.Fallback)}
	labels := map[string]bool{}
	for _, l := range r.Labels {
		key := strings.ToLower(l.Label)
		if key == "" || labels[key] {
			errs = append(errs, fmt.Errorf("라벨 %q가 비었거나 겹침", l.Label))
		}
		labels[key] = true
		errs = append(errs, known("labels", l.Section))
	}
	// type은 대소문자를 구분하지 않고 찾는다.
	types := map[string]string{}
	for _, t := range slices.Sorted(maps.Keys(r.Types)) {
		key := strings.ToLower(t)
		if _, dup := types[key]; dup {
			errs = append(errs, fmt.Errorf("type %q가 겹침", t))
		}
		types[key] = r.Types[t]
		errs = append(errs, known("types", r.Types[t]))
	}
	r.Types = types
	return errors.Join(errs...)
}
