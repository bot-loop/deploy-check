// Package compare는 같은 요청을 기존 버전 둘과 새 버전에 보내 새 버전에서만 달라진 응답을 찾는다.
package compare

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"go.yaml.in/yaml/v4"

	"github.com/bot-loop/deploy-check/run"
)

var (
	namePattern   = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)
	headerPattern = regexp.MustCompile("^[A-Za-z0-9!#$%&'*+.^_`|~-]+$")

	methods = []string{
		http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete,
	}
	// 요청 파일은 저장소에 올리는 파일이라 이름에 이 말이 든 헤더를 비밀값으로 보고 거부한다.
	secretWords = []string{
		"auth", "cookie", "credential", "jwt", "key", "passwd", "password", "secret", "session", "signature", "token",
	}
)

// Requests는 비교에 보낼 요청 파일의 내용이다.
type Requests struct {
	Service string
	Items   []Request
	Digest  string // 파일의 "sha256:<hex>"
}

// Request는 요청 하나다.
type Request struct {
	Name    string
	Method  string
	Path    string
	Headers map[string]string
	Body    []byte // json 필드를 직렬화한 값. 없으면 nil
}

type requestsFile struct {
	SchemaVersion int    `yaml:"schema_version"`
	Service       string `yaml:"service"`
	Requests      []struct {
		Name    string            `yaml:"name"`
		Method  string            `yaml:"method"`
		Path    string            `yaml:"path"`
		Headers map[string]string `yaml:"headers"`
		JSON    any               `yaml:"json"`
	} `yaml:"requests"`
}

// LoadRequests는 요청 파일을 읽고 검사한다. 오류는 run.ErrInput으로 감싼다.
func LoadRequests(path string) (Requests, error) {
	r, err := loadRequests(path)
	if err != nil {
		return Requests{}, fmt.Errorf("%w: requests: %w", run.ErrInput, err)
	}
	return r, nil
}

func loadRequests(path string) (Requests, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Requests{}, err
	}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	var f requestsFile
	if err := dec.Decode(&f); err != nil {
		return Requests{}, yamlError(err)
	}
	var rest any
	if err := dec.Decode(&rest); !errors.Is(err, io.EOF) {
		return Requests{}, errors.New("YAML 문서는 하나여야 함")
	}
	switch {
	case f.SchemaVersion != 1:
		return Requests{}, errors.New("schema_version은 1이어야 함")
	case !namePattern.MatchString(f.Service):
		return Requests{}, fmt.Errorf("service %q는 이름 규칙에 맞지 않음", f.Service)
	case len(f.Requests) == 0:
		return Requests{}, errors.New("requests가 비어 있음")
	}

	out := Requests{Service: f.Service, Digest: fmt.Sprintf("sha256:%x", sha256.Sum256(data))}
	seen := map[string]bool{}
	for _, q := range f.Requests {
		req := Request{Name: q.Name, Method: q.Method, Path: q.Path, Headers: q.Headers}
		if !namePattern.MatchString(q.Name) || seen[q.Name] {
			return Requests{}, fmt.Errorf("요청 이름 %q는 이름 규칙에 맞지 않거나 중복됨", q.Name)
		}
		seen[q.Name] = true
		if !slices.Contains(methods, q.Method) {
			return Requests{}, fmt.Errorf("%s: method %q는 허용하지 않음", q.Name, q.Method)
		}
		if err := checkPath(q.Path); err != nil {
			return Requests{}, fmt.Errorf("%s: %w", q.Name, err)
		}
		if err := checkHeaders(q.Headers); err != nil {
			return Requests{}, fmt.Errorf("%s: %w", q.Name, err)
		}
		if q.JSON != nil {
			if req.Body, err = json.Marshal(q.JSON); err != nil {
				return Requests{}, fmt.Errorf("%s: json: %w", q.Name, err)
			}
		}
		out.Items = append(out.Items, req)
	}
	return out, nil
}

// yamlError는 헤더 값이 섞일 수 있는 라이브러리 오류 문구를 버리고 줄 번호만 남긴다.
func yamlError(err error) error {
	const message = "YAML 문법이나 필드가 틀림"
	var load *yaml.LoadError
	if errors.As(err, &load) && load.Mark.Line > 0 {
		return fmt.Errorf("%s(%d번째 줄)", message, load.Mark.Line)
	}
	return errors.New(message)
}

func checkPath(path string) error {
	_, err := url.ParseRequestURI(path)
	if err != nil || !strings.HasPrefix(path, "/") || strings.HasPrefix(path, "//") || strings.Contains(path, "#") {
		return fmt.Errorf("path %q는 /로 시작하는 경로여야 함", path)
	}
	return nil
}

// checkHeaders의 오류에는 비밀값일 수 있는 헤더 값을 싣지 않는다.
func checkHeaders(headers map[string]string) error {
	seen := map[string]bool{}
	for name, value := range headers {
		key := http.CanonicalHeaderKey(name)
		switch {
		case !headerPattern.MatchString(name):
			// "X-API-Key:값"처럼 콜론 뒤에 공백이 없으면 값이 이름에 붙는다.
			return errors.New("이름 규칙에 맞지 않는 헤더가 있음")
		case seen[key]:
			return fmt.Errorf("헤더 %s가 중복됨", key)
		case deniedHeader(key):
			return fmt.Errorf("헤더 %s는 요청 파일에 넣을 수 없음", key)
		case strings.ContainsFunc(value, unicode.IsControl):
			return fmt.Errorf("헤더 %s의 값에 제어 문자가 있음", key)
		}
		seen[key] = true
	}
	return nil
}

// deniedHeader는 비밀값을 싣는 이름과 대상 주소를 바꾸는 Host를 찾는다.
func deniedHeader(name string) bool {
	name = strings.ToLower(name)
	return name == "host" || slices.ContainsFunc(secretWords, func(word string) bool {
		return strings.Contains(name, word)
	})
}
