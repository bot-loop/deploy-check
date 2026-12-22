package suite

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// Violation은 lint 위반 하나다.
type Violation struct {
	File   string // expect/ 아래 상대 경로
	Line   int    // 파일 전체 위반이면 0
	Rule   string
	Detail string
}

// String은 "<파일>:<줄>: <규칙>: <설명>"이다. 파일 이름과 내용은 PR 작성자가 정하므로
// CI 러너가 명령("::", "##[")으로 읽지 않게 쓴다.
func (v Violation) String() string {
	return strings.ReplaceAll(fmt.Sprintf("%s:%d: %s: %s", QuotePath(v.File), v.Line, v.Rule, v.Detail), "##[", "## [")
}

// QuotePath는 plainPath 밖의 문자가 있는 경로를 따옴표로 감싼다. 줄바꿈이 이스케이프되고
// 줄이 "::"로 시작하지 않는다. "##["는 그대로 남으므로 부르는 쪽이 바꾼다.
func QuotePath(file string) string {
	if strings.ContainsFunc(file, func(r rune) bool { return !strings.ContainsRune(plainPath, r) }) {
		return strconv.Quote(file)
	}
	return file
}

const plainPath = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789._-/"

// 실패를 숨기거나(skip, repeat, retry) 대상을 바꾸는(variable, proxy, resolve) 옵션을 막는 허용 목록.
var allowedOptions = []string{"compressed", "delay", "location", "max-redirs"}

const targetPrefix = "{{base_url}}/"

// Lint는 읽은 기대값이 판정에 쓸 수 있는 내용인지 검사한다.
func (s Suite) Lint() []Violation {
	var out []Violation
	add := func(file string, line int, rule, detail string) {
		if file != "" {
			file = "/" + file
		}
		out = append(out, Violation{File: s.name + file, Line: line, Rule: rule, Detail: detail})
	}
	if len(s.Files) == 0 {
		add("", 0, "no_request", ".hurl 파일이 없음")
	}
	failurePath := false
	for _, f := range s.Files {
		if len(f.Entries) == 0 {
			add(f.Name, 0, "no_request", "요청이 없음")
		}
		for _, e := range f.Entries {
			switch e.Status {
			case "":
				add(f.Name, e.Line, "no_assert", "응답 절이 없는 요청")
			case "*":
				add(f.Name, e.Line, "status_wildcard", "상태 코드를 적어야 함")
			}
			failurePath = failurePath || strings.HasPrefix(e.Status, "4")
			if !strings.HasPrefix(e.URL, targetPrefix) {
				add(f.Name, e.Line, "target", "URL은 "+targetPrefix+"로 시작해야 함")
			}
			for _, o := range e.Options {
				if name, _, _ := strings.Cut(o.Text, ":"); !slices.Contains(allowedOptions, name) {
					add(f.Name, o.Line, "option", fmt.Sprintf("허용하지 않는 옵션 %q", name))
				}
			}
		}
	}
	if !failurePath {
		add("", 0, "no_failure_path", "4xx를 기대하는 요청이 없음")
	}
	return out
}
