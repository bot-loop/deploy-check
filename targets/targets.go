// Package targets는 확인할 서비스의 허용 목록과 설정 저장소에서 버전을 읽는 규칙이다.
package targets

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"regexp"
	"strings"
	"time"

	"go.yaml.in/yaml/v4"

	"github.com/bot-loop/deploy-check/run"
)

const schemaVersion = 1

var (
	repositoryPattern = regexp.MustCompile(`^[A-Za-z0-9-]+/[A-Za-z0-9_.-]+$`)
	// 기대값 디렉터리 이름 규칙과 같다. 출력 폴더 이름으로도 쓴다.
	servicePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)
)

// Rules는 규칙 파일의 내용이다.
type Rules struct {
	SchemaVersion int          `yaml:"schema_version"`
	Repositories  []Repository `yaml:"repositories"`
}

// Repository는 push를 받아들이는 설정 저장소 하나다.
type Repository struct {
	Name     string    `yaml:"name"`
	Branch   string    `yaml:"branch"`
	Services []Service `yaml:"services"`
}

// Service는 확인할 서비스 하나다.
type Service struct {
	Repository string      `yaml:"-"` // 이 서비스를 적은 설정 저장소. 규칙 파일의 값
	Service    string      `yaml:"service"`
	File       string      `yaml:"file"`
	Extract    VersionRule `yaml:"version"`
	Target     string      `yaml:"target"`
	Probe      Probe       `yaml:"probe"`
	// SourceRepository와 SuspectPaths는 관련 PR 계산(#12)이 읽는다.
	SourceRepository string              `yaml:"source_repository"`
	SuspectPaths     map[string][]string `yaml:"suspect_paths"`
}

// Probe는 규칙 파일의 버전 확인 방법이다.
type Probe struct {
	Path   string `yaml:"path"`
	Header string `yaml:"header"`
}

// Load는 path의 규칙 파일을 읽고 검사한다. 모르는 필드와 두 번째 문서를 거부한다.
func Load(path string) (Rules, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Rules{}, err
	}
	var r Rules
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&r); err != nil {
		return Rules{}, fmt.Errorf("%s: %w", path, err)
	}
	if err := dec.Decode(new(any)); !errors.Is(err, io.EOF) {
		return Rules{}, fmt.Errorf("%s: YAML 문서는 하나여야 함", path)
	}
	if err := r.check(); err != nil {
		return Rules{}, fmt.Errorf("%s: %w", path, err)
	}
	return r, nil
}

func (r *Rules) check() error {
	if r.SchemaVersion != schemaVersion {
		return fmt.Errorf("schema_version은 %d이어야 함", schemaVersion)
	}
	if len(r.Repositories) == 0 {
		return errors.New("repositories가 비어 있음")
	}
	repositories, services := map[string]bool{}, map[string]bool{}
	for _, repo := range r.Repositories {
		// GitHub의 저장소 이름은 대소문자를 구분하지 않는다.
		key := strings.ToLower(repo.Name)
		switch {
		case !repositoryPattern.MatchString(repo.Name):
			return fmt.Errorf("저장소 이름 %q가 틀림", repo.Name)
		case repositories[key]:
			return fmt.Errorf("저장소 %q가 두 번 나옴", repo.Name)
		case repo.Branch == "":
			return fmt.Errorf("%s: branch가 필요함", repo.Name)
		case len(repo.Services) == 0:
			return fmt.Errorf("%s: services가 비어 있음", repo.Name)
		}
		repositories[key] = true
		for i := range repo.Services {
			s := &repo.Services[i]
			if services[s.Service] {
				return fmt.Errorf("서비스 %q가 두 번 나옴", s.Service)
			}
			services[s.Service] = true
			s.Repository = repo.Name
			if err := s.check(); err != nil {
				return fmt.Errorf("서비스 %q: %w", s.Service, err)
			}
		}
	}
	return nil
}

// check는 s를 검사하고 대상 주소를 결과에 남는 모양으로 바꾼다.
func (s *Service) check() error {
	if !servicePattern.MatchString(s.Service) {
		return fmt.Errorf("이름은 %s 형식이어야 함", servicePattern)
	}
	// ".."과 "./", 겹친 "/"는 정리한 경로와 달라진다.
	if s.File == "" || s.File != path.Clean(s.File) || path.IsAbs(s.File) ||
		s.File == "." || s.File == ".." || strings.HasPrefix(s.File, "../") {
		return fmt.Errorf("file %q는 저장소 안의 상대 경로여야 함", s.File)
	}
	if err := s.Extract.check(); err != nil {
		return err
	}
	target, err := run.ParseTarget(s.Target)
	if err != nil {
		return err
	}
	s.Target = target
	// 설정 커밋은 배포가 끝나기 전에 오므로 버전 확인 없이 실행하지 않는다.
	// Want와 Wait는 실행할 때 정해져 여기서는 자리만 채운다.
	if err := (run.Probe{Path: s.Probe.Path, Header: s.Probe.Header, Want: "-", Wait: time.Second}).Check(); err != nil {
		return fmt.Errorf("probe: %w", err)
	}
	if s.SourceRepository != "" && !repositoryPattern.MatchString(s.SourceRepository) {
		return fmt.Errorf("source_repository %q가 틀림", s.SourceRepository)
	}
	return nil
}
