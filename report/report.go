// Package report는 출력 디렉터리의 결과 파일을 report.json의 내용으로 모은다. 확인을 실행하지 않는다.
package report

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"

	"github.com/bot-loop/deploy-check/compare"
	"github.com/bot-loop/deploy-check/notes"
	"github.com/bot-loop/deploy-check/run"
	"github.com/bot-loop/deploy-check/suspects"
)

const (
	schemaVersion = 1
	resultFile    = "result.json"
	compareFile   = "compare.json"
	suspectsFile  = "suspects.json"
	notesFile     = "notes.json"
	markdownFile  = "notes.md"
)

// Report는 report.json의 내용이다. 필드의 뜻은 docs/report-format.md에 있다.
type Report struct {
	SchemaVersion int              `json:"schema_version"`
	Service       string           `json:"service"`
	TargetVersion string           `json:"target_version"`
	Verdict       run.Verdict      `json:"verdict"`
	Reason        run.Reason       `json:"reason,omitempty"` // Undecidable일 때만
	Expect        run.Result       `json:"expect"`
	Compare       *compare.Report  `json:"compare"`  // 없으면 null
	Suspects      *suspects.Report `json:"suspects"` // 없으면 null
	Notes         *NotesLink       `json:"notes"`    // 없으면 null
}

// NotesLink는 노트 파일을 가리킨다.
type NotesLink struct {
	File     string `json:"file"`
	SHA256   string `json:"sha256"`    // 16진 64자
	Size     int    `json:"size"`      // 바이트
	CheckURL string `json:"check_url"` // 노트에 적은 확인 결과 링크
}

// Build는 dir의 결과 파일을 읽어 모은다. result.json만 필수다.
// 모든 파일의 schema_version, service, target_version이 맞아야 한다.
func Build(dir string, requireCompare bool) (Report, error) {
	expect, err := read[run.Result](dir, resultFile)
	if err != nil {
		return Report{}, err
	}
	if expect == nil {
		return Report{}, fmt.Errorf("%s: %w", filepath.Join(dir, resultFile), fs.ErrNotExist)
	}
	if expect.Service == "" || expect.TargetVersion == "" || !known(expect.Verdict) {
		return Report{}, fmt.Errorf("%s: service, target_version, verdict가 필요함", resultFile)
	}
	r := Report{
		SchemaVersion: schemaVersion, Service: expect.Service, TargetVersion: expect.TargetVersion, Expect: *expect,
	}
	// check는 name의 내용이 result.json과 같은 배포의 것인지 본다. 이전 실행이 남긴 파일이 섞이지 않게 한다.
	check := func(name string, schema int, service, version string) error {
		if schema != schemaVersion {
			return fmt.Errorf("%s: schema_version %d은 읽지 못함", name, schema)
		}
		if service != r.Service || version != r.TargetVersion {
			return fmt.Errorf("%s: %q@%q의 결과임. %s은 %q@%q", name, service, version, resultFile, r.Service, r.TargetVersion)
		}
		return nil
	}
	if err := check(resultFile, expect.SchemaVersion, expect.Service, expect.TargetVersion); err != nil {
		return Report{}, err
	}

	if r.Compare, err = read[compare.Report](dir, compareFile); err != nil {
		return Report{}, err
	}
	if c := r.Compare; c != nil {
		if err := check(compareFile, c.SchemaVersion, c.Service, c.TargetVersion); err != nil {
			return Report{}, err
		}
		if !known(c.Verdict) {
			return Report{}, fmt.Errorf("%s: 모르는 verdict %q", compareFile, c.Verdict)
		}
	}
	if r.Suspects, err = read[suspects.Report](dir, suspectsFile); err != nil {
		return Report{}, err
	}
	if s := r.Suspects; s != nil {
		if err := check(suspectsFile, s.SchemaVersion, s.Service, s.TargetVersion); err != nil {
			return Report{}, err
		}
		// suspects는 실패한 확인에서만 만든다. 다른 판정 옆에 있으면 앞 실행의 것이다.
		if expect.Verdict != run.Fail {
			return Report{}, fmt.Errorf("%s: %s의 verdict가 %q라 알림 대상이 있을 수 없음", suspectsFile, resultFile, expect.Verdict)
		}
	}
	n, err := read[notes.Notes](dir, notesFile)
	if err != nil {
		return Report{}, err
	}
	if n != nil {
		if err := check(notesFile, n.SchemaVersion, n.Service, n.TargetVersion); err != nil {
			return Report{}, err
		}
		markdown, err := os.ReadFile(filepath.Join(dir, markdownFile))
		if err != nil {
			return Report{}, err
		}
		r.Notes = &NotesLink{
			File: markdownFile, SHA256: fmt.Sprintf("%x", sha256.Sum256(markdown)),
			Size: len(markdown), CheckURL: n.Check.URL,
		}
	}

	r.Verdict, r.Reason = overall(r.Expect, r.Compare, requireCompare)
	return r, nil
}

func known(v run.Verdict) bool {
	return slices.Contains([]run.Verdict{run.Pass, run.Fail, run.Undecidable}, v)
}

// overall은 기대값과 비교를 합친다. 실패가 하나라도 있으면 실패, 없고 판정 불가가 있으면 판정 불가다.
// 요구한 비교가 없으면 통과를 판정 불가로 바꾼다.
func overall(expect run.Result, c *compare.Report, requireCompare bool) (run.Verdict, run.Reason) {
	switch {
	case expect.Verdict == run.Fail || (c != nil && c.Verdict == run.Fail):
		return run.Fail, ""
	case expect.Verdict == run.Undecidable:
		return run.Undecidable, expect.Reason
	case c != nil && c.Verdict == run.Undecidable:
		return run.Undecidable, c.Reason
	case c == nil && requireCompare:
		return run.Undecidable, run.CompareMissing
	}
	return run.Pass, ""
}

// read는 dir의 name을 읽는다. 파일이 없으면 nil이다. 모르는 필드와 뒤에 붙은 값을 거부한다.
func read[T any](dir, name string) (*T, error) {
	f, err := os.Open(filepath.Join(dir, name))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	dec := json.NewDecoder(f)
	dec.DisallowUnknownFields()
	v := new(T)
	if err := dec.Decode(v); err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("%s: JSON 값은 하나여야 함", name)
	}
	return v, nil
}
