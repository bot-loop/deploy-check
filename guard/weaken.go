package guard

import (
	"cmp"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/bot-loop/deploy-check/suite"
)

// Weakening.Kind의 값.
const (
	kindFileRemoved     = "file_removed"
	kindRequestRemoved  = "request_removed"
	kindStatusChanged   = "status_changed"
	kindStatusWidened   = "status_widened"
	kindAssertRemoved   = "assert_removed"
	kindDurationRelaxed = "duration_relaxed"
	kindOptionAdded     = "option_added"
	kindUnreadable      = "unreadable"
)

// Weakening은 기대값이 약해졌을 수 있는 변경 하나다.
type Weakening struct {
	Path   string
	Line   int // After의 줄. 지워진 것은 Before의 줄
	Kind   string
	Before string
	After  string
}

// FindWeakenings는 바뀐 .hurl과 meta.yaml의 앞뒤를 비교한다. 줄 이동과 주석 변경은 세지 않는다.
func FindWeakenings(changes []FileChange) []Weakening {
	var out []Weakening
	for _, c := range changes {
		isHurl := strings.HasSuffix(c.Path, ".hurl")
		switch {
		case !isHurl && path.Base(c.Path) != "meta.yaml":
		case c.After == nil:
			out = append(out, Weakening{Path: c.Path, Kind: kindFileRemoved})
		case isHurl:
			out = append(out, compareHurl(c)...)
		}
	}
	return out
}

type requestKey struct{ method, url string }

func compareHurl(c FileChange) []Weakening {
	before, beforeViolations := suite.ParseFile(c.Path, c.Before)
	after, afterViolations := suite.ParseFile(c.Path, c.After)
	if v := append(afterViolations, beforeViolations...); len(v) > 0 {
		return []Weakening{{Path: c.Path, Line: v[0].Line, Kind: kindUnreadable, After: v[0].Detail}}
	}
	// 메서드와 URL이 같은 요청을 나온 순서로 짝짓는다.
	rest := map[requestKey][]suite.Entry{}
	for _, e := range after.Entries {
		key := requestKey{e.Method, e.URL}
		rest[key] = append(rest[key], e)
	}
	var out []Weakening
	for _, b := range before.Entries {
		key := requestKey{b.Method, b.URL}
		if len(rest[key]) == 0 {
			out = append(out, Weakening{Path: c.Path, Line: b.Line, Kind: kindRequestRemoved, Before: b.Method + " " + b.URL})
			continue
		}
		a := rest[key][0]
		rest[key] = rest[key][1:]
		out = append(out, compareEntry(c.Path, b, a)...)
	}
	return out
}

func compareEntry(file string, b, a suite.Entry) []Weakening {
	var out []Weakening
	add := func(line int, kind, before, after string) {
		out = append(out, Weakening{Path: file, Line: line, Kind: kind, Before: before, After: after})
	}
	open := func(status string) bool { return status == "" || status == "*" }
	switch {
	case a.Status == b.Status || b.Status == "":
	case open(a.Status):
		add(a.Line, kindStatusWidened, b.Status, a.Status)
	case b.Status != "*":
		add(a.Line, kindStatusChanged, b.Status, a.Status)
	}

	added := texts(missing(a.Asserts, b.Asserts))
	for _, line := range missing(b.Asserts, a.Asserts) {
		limit, isDuration := durationLimit(line.Text)
		tightest, found := tightestDuration(a.Asserts)
		if !isDuration || !found {
			add(line.Line, kindAssertRemoved, line.Text, added)
			continue
		}
		// 새 요청의 가장 좁은 상한이 이전 상한 이하면 약해지지 않았다.
		if now, _ := durationLimit(tightest.Text); now > limit {
			add(tightest.Line, kindDurationRelaxed, line.Text, tightest.Text)
		}
	}

	removed := texts(missing(b.Options, a.Options))
	for _, o := range missing(a.Options, b.Options) {
		add(o.Line, kindOptionAdded, removed, o.Text)
	}
	return out
}

// missing은 from에 있고 in에 없는 줄이다. 같은 문구는 개수까지 센다.
func missing(from, in []suite.Line) []suite.Line {
	count := map[string]int{}
	for _, l := range in {
		count[l.Text]++
	}
	var out []suite.Line
	for _, l := range from {
		if count[l.Text] > 0 {
			count[l.Text]--
			continue
		}
		out = append(out, l)
	}
	return out
}

func texts(lines []suite.Line) string {
	out := make([]string, len(lines))
	for i, l := range lines {
		out[i] = l.Text
	}
	return strings.Join(out, "\n")
}

var durationAssert = regexp.MustCompile(`^duration[ \t]+(<=?)[ \t]*([0-9]{1,18})$`)

// durationLimit는 "duration < N", "duration <= N"을 미만 상한으로 바꾼다.
func durationLimit(text string) (int64, bool) {
	m := durationAssert.FindStringSubmatch(text)
	if m == nil {
		return 0, false
	}
	n, err := strconv.ParseInt(m[2], 10, 64)
	if err != nil {
		return 0, false
	}
	if m[1] == "<=" {
		n++
	}
	return n, true
}

func tightestDuration(lines []suite.Line) (suite.Line, bool) {
	durations := slices.DeleteFunc(slices.Clone(lines), func(l suite.Line) bool {
		_, ok := durationLimit(l.Text)
		return !ok
	})
	if len(durations) == 0 {
		return suite.Line{}, false
	}
	return slices.MinFunc(durations, func(a, b suite.Line) int {
		x, _ := durationLimit(a.Text)
		y, _ := durationLimit(b.Text)
		return cmp.Compare(x, y)
	}), true
}
