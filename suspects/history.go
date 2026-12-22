package suspects

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// History는 이전에 통과한 버전을 알려 준다.
type History interface {
	// LastPass는 service의 기대값 확인이 마지막으로 통과한 버전이다. 통과가 없으면 ""이다.
	LastPass(service string) (string, error)
}

// SpanFile은 spans.jsonl 하나에서 이전 통과를 찾는다.
type SpanFile string

// LastPass는 History를 구현한다. 파일이 없으면 통과가 없는 것이다.
func (f SpanFile) LastPass(service string) (string, error) {
	data, err := os.ReadFile(string(f))
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	version := ""
	for i, line := range strings.Split(string(data), "\n") {
		if line == "" {
			continue
		}
		// 속성 이름은 runrecord가 쓰는 것이다.
		var span struct {
			Service string `json:"bot.deploy_check.service"`
			Verdict string `json:"bot.deploy_check.verdict"`
			Version string `json:"bot.deploy_check.target_version"`
			Kind    string `json:"bot.deploy_check.kind"`
		}
		if err := json.Unmarshal([]byte(line), &span); err != nil {
			// 읽지 못한 줄을 건너뛰면 더 오래된 버전을 고를 수 있다.
			return "", fmt.Errorf("%s:%d: %w", f, i+1, err)
		}
		if span.Service == service && span.Verdict == "pass" && (span.Kind == "expect" || span.Kind == "") {
			version = span.Version
		}
	}
	return version, nil
}

// SpanDir은 handle의 출력 폴더다. 서비스마다 <dir>/<service>/spans.jsonl을 읽는다.
type SpanDir string

// LastPass는 History를 구현한다.
func (d SpanDir) LastPass(service string) (string, error) {
	return SpanFile(filepath.Join(string(d), service, "spans.jsonl")).LastPass(service)
}
