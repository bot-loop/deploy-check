package suite

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

const maxFile = 1 << 20

// File은 .hurl 파일 하나다.
type File struct {
	Name    string
	Entries []Entry
}

// Entry는 요청 하나와 그 응답 절이다.
type Entry struct {
	Line    int
	Method  string
	URL     string
	Status  string // "200", "*", 응답 절이 없으면 ""
	Options []Line // [Options]의 "이름: 값"
	Asserts []Line // 응답 헤더, 응답 본문, [Asserts]. 상태는 Status에만 둠
}

// Line은 파일의 한 줄이다.
type Line struct {
	Line int
	Text string // 앞뒤 공백과 주석을 뺀 값
}

var (
	responseLine = regexp.MustCompile(`^HTTP(?:/1\.0|/1\.1|/2|/3)? (\*|[1-5][0-9]{2})$`)
	requestLine  = regexp.MustCompile(`^([A-Z]+) (\S+)$`)
	sectionLine  = regexp.MustCompile(`^\[([A-Za-z]+)\]$`)
	headerLine   = regexp.MustCompile(`^[A-Za-z0-9-]+:.*$`)
	paramLine    = regexp.MustCompile(`^[A-Za-z0-9_-]+:.*$`)
	// 질의 이름은 소문자로 시작한다. 대문자 메서드로 시작하는 줄을 단언으로 세지 않는다.
	assertLine = regexp.MustCompile(`^[a-z][a-z0-9]*[ \t]`)
)

// 섹션 이름과 응답 절에 두는지 여부.
var sections = map[string]bool{
	"Query": false, "Form": false, "Cookies": false, "Options": false,
	"Captures": true, "Asserts": true,
}

type parser struct {
	name       string
	src        string
	lines      []string
	starts     []int // 줄이 시작하는 src 위치
	entries    []Entry
	violations []Violation
	response   bool   // 마지막 요청의 응답 줄을 지났는지
	section    string // 현재 섹션. 헤더 자리면 ""
	body       bool   // 현재 절의 본문을 지났는지
}

// ParseFile은 v0.1이 허용하는 Hurl 문법을 줄 단위로 읽는다. 모르는 줄은 syntax 위반이다.
func ParseFile(name string, src []byte) (File, []Violation) {
	p := parser{name: name}
	switch {
	case len(src) > maxFile:
		p.violate(0, "syntax", "파일이 1MiB를 넘음")
	case !utf8.Valid(src):
		p.violate(0, "syntax", "UTF-8이 아님")
	default:
		p.src = string(src)
		p.lines = strings.Split(p.src, "\n")
		p.starts = make([]int, len(p.lines))
		for i := 1; i < len(p.lines); i++ {
			p.starts[i] = p.starts[i-1] + len(p.lines[i-1]) + 1
		}
		for i := 0; i < len(p.lines); i++ {
			i = p.line(i)
		}
	}
	return File{Name: name, Entries: p.entries}, p.violations
}

func (p *parser) violate(line int, rule, detail string) {
	p.violations = append(p.violations, Violation{File: p.name, Line: line, Rule: rule, Detail: detail})
}

func (p *parser) unknown(line int, text string) {
	p.violate(line, "syntax", fmt.Sprintf("허용하지 않는 줄 %q", text))
}

// line은 i번째 줄을 처리하고 마지막으로 읽은 줄의 번호를 돌려준다.
func (p *parser) line(i int) int {
	raw := strings.TrimSuffix(p.lines[i], "\r")
	n := i + 1
	if strings.ContainsFunc(raw, func(r rune) bool { return r != '\t' && unicode.IsControl(r) }) {
		p.violate(n, "syntax", "제어 문자가 있음")
		return i
	}
	text := strings.TrimSpace(raw)
	if text == "" || strings.HasPrefix(text, "#") {
		return i
	}
	if m := responseLine.FindStringSubmatch(text); m != nil {
		if len(p.entries) == 0 || p.response {
			p.violate(n, "syntax", "요청 없이 응답 줄이 있음")
			return i
		}
		p.entries[len(p.entries)-1].Status = m[1]
		p.response, p.section, p.body = true, "", false
		return i
	}
	if m := requestLine.FindStringSubmatch(text); m != nil && m[1] != "HTTP" {
		p.entries = append(p.entries, Entry{Line: n, Method: m[1], URL: m[2]})
		p.response, p.section, p.body = false, "", false
		return i
	}
	// 첫 요청 앞에는 주석과 빈 줄만 온다. 본문 뒤에는 다음 응답이나 요청만 온다.
	if len(p.entries) == 0 || p.body {
		p.unknown(n, text)
		return i
	}
	if m := sectionLine.FindStringSubmatch(text); m != nil {
		if inResponse, ok := sections[m[1]]; !ok || inResponse != p.response {
			p.unknown(n, text)
			return i
		}
		p.section = m[1]
		return i
	}
	if text[0] == '{' || text[0] == '[' {
		return p.jsonBody(i)
	}
	p.content(n, text)
	return i
}

// content는 헤더 줄과 섹션 안의 줄을 처리한다.
func (p *parser) content(n int, text string) {
	e := &p.entries[len(p.entries)-1]
	if p.section == "Asserts" {
		stripped := stripAssertComment(text)
		// ```는 여러 줄 문자열의 시작이라 다음 줄을 단언으로 셀 수 없다.
		if !assertLine.MatchString(stripped) || strings.Contains(stripped, "```") {
			p.unknown(n, text)
			return
		}
		e.Asserts = append(e.Asserts, Line{Line: n, Text: stripped})
		return
	}
	stripped := stripValueComment(text)
	pattern := paramLine
	if p.section == "" {
		pattern = headerLine
	}
	if !pattern.MatchString(stripped) {
		p.unknown(n, text)
		return
	}
	switch {
	case p.section == "" && p.response:
		e.Asserts = append(e.Asserts, Line{Line: n, Text: stripped})
	case p.section == "Options":
		e.Options = append(e.Options, Line{Line: n, Text: stripped})
	case p.section == "Captures":
		// 캡처는 --variable 값을 덮어써 뒤 요청의 대상을 바꾼다.
		if name, _, _ := strings.Cut(stripped, ":"); name == "base_url" {
			p.violate(n, "target", "base_url은 캡처할 수 없음")
		}
	}
}

// jsonBody는 i번째 줄에서 시작하는 JSON 값 하나를 읽는다. 값 뒤에 같은 줄의 다른 글자가 있으면 위반이다.
func (p *parser) jsonBody(i int) int {
	rest := p.src[p.starts[i]:]
	dec := json.NewDecoder(strings.NewReader(rest))
	var value json.RawMessage
	if err := dec.Decode(&value); err != nil {
		p.violate(i+1, "syntax", "JSON 본문이 틀렸거나 끝나지 않음")
		return len(p.lines) - 1
	}
	end := int(dec.InputOffset())
	last := i + strings.Count(rest[:end], "\n")
	if tail, _, _ := strings.Cut(rest[end:], "\n"); strings.TrimSpace(tail) != "" {
		p.violate(last+1, "syntax", "JSON 본문 뒤에 글자가 있음")
		return last
	}
	if p.response {
		e := &p.entries[len(p.entries)-1]
		text := strings.ReplaceAll(string(value), "\r", "")
		e.Asserts = append(e.Asserts, Line{Line: i + 1, Text: text})
	}
	p.body = true
	return last
}

// stripAssertComment는 따옴표와 정규식 밖의 # 뒤를 지운다.
func stripAssertComment(s string) string {
	var quote byte // 열린 ", `, /
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case quote != 0 && c == '\\':
			i++
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case c == '"' || c == '`' || c == '/':
			quote = c
		case c == '#':
			return strings.TrimSpace(s[:i])
		}
	}
	return s
}

// stripValueComment는 헤더와 "이름: 값" 줄에서 \로 가리지 않은 # 뒤를 지운다. 여기서 따옴표는 값의 일부다.
func stripValueComment(s string) string {
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\\':
			i++
		case '#':
			return strings.TrimSpace(s[:i])
		}
	}
	return s
}
