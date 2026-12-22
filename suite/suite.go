// Package suite는 기대값 디렉터리를 읽고 Hurl 없이 검사한다.
package suite

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
)

// Suite는 서비스 하나의 기대값이다.
type Suite struct {
	Dir    string
	Meta   Meta
	Files  []File // 이름순
	Digest string // "sha256:<hex>". meta.yaml과 .hurl의 이름과 내용으로 계산

	name string // 디렉터리 이름
}

var namePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)

// Load는 dir을 읽는다. 반환하는 위반은 meta, 이름, 파일 종류, 문법이고 내용 검사는 Lint가 한다.
// error는 읽기 실패만이다.
func Load(dir string) (Suite, []Violation, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return Suite{}, nil, err
	}
	s := Suite{Dir: dir, name: filepath.Base(abs)}
	entries, err := os.ReadDir(dir) // 이름순
	if err != nil {
		return Suite{}, nil, err
	}
	var out []Violation
	add := func(file, rule, detail string) {
		out = append(out, Violation{File: path.Join(s.name, file), Rule: rule, Detail: detail})
	}
	if !namePattern.MatchString(s.name) {
		add("", "name", "디렉터리 이름이 "+namePattern.String()+"에 맞지 않음")
	}

	digest := sha256.New()
	hasMeta := false
	for _, e := range entries {
		name := e.Name()
		stem, isHurl := strings.CutSuffix(name, ".hurl")
		// 심볼릭 링크와 하위 디렉터리는 일반 파일이 아니라서 여기서 걸린다.
		if !e.Type().IsRegular() || (!isHurl && name != metaFile) {
			add(name, "unexpected_file", metaFile+"과 .hurl 일반 파일만 둘 수 있음")
			continue
		}
		data, err := readFile(filepath.Join(dir, name))
		if err != nil {
			return Suite{}, out, err
		}
		_, _ = fmt.Fprintf(digest, "%q %d\n", name, len(data))
		_, _ = digest.Write(data)
		if !isHurl {
			hasMeta = true
			if s.Meta, err = parseMeta(data, s.name); err != nil {
				add(name, "meta_invalid", fmt.Sprintf("%q", err.Error()))
			}
			continue
		}
		if !namePattern.MatchString(stem) {
			add(name, "name", "파일 이름이 "+namePattern.String()+"에 맞지 않음")
		}
		file, violations := ParseFile(name, data)
		for _, v := range violations {
			v.File = path.Join(s.name, v.File)
			out = append(out, v)
		}
		s.Files = append(s.Files, file)
	}
	if !hasMeta {
		add(metaFile, "meta_missing", metaFile+"이 없음")
	}
	s.Digest = "sha256:" + hex.EncodeToString(digest.Sum(nil))
	return s, out, nil
}

// readFile은 상한보다 1바이트 더 읽어 초과를 ParseFile에 알린다.
func readFile(name string) (data []byte, err error) {
	f, err := os.Open(name)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	return io.ReadAll(io.LimitReader(f, maxFile+1))
}

// LintRoot는 root 아래의 서비스 디렉터리를 모두 검사한다. 읽기 실패가 있어도 나머지를 검사하고
// 오류를 함께 돌려준다.
func LintRoot(root string) (suites int, v []Violation, err error) {
	entries, err := os.ReadDir(root)
	if err != nil {
		return 0, nil, err
	}
	for _, e := range entries {
		if !e.IsDir() {
			v = append(v, Violation{File: e.Name(), Rule: "unexpected_file", Detail: "서비스 디렉터리만 둘 수 있음"})
			continue
		}
		suites++
		s, loaded, lerr := Load(filepath.Join(root, e.Name()))
		v = append(v, loaded...)
		if lerr != nil {
			err = errors.Join(err, lerr)
			continue
		}
		v = append(v, s.Lint()...)
	}
	return suites, v, err
}
