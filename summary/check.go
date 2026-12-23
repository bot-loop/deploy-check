package summary

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// maxSentence는 문장 하나의 글자 수 상한이다.
const maxSentence = 300

// Reference는 문장 안의 PR 번호 표기다. #뒤의 숫자를 모두 읽는다.
var Reference = regexp.MustCompile(`#[0-9]+`)

// 링크, 멘션, HTML, Markdown 링크와 코드가 되는 것.
var unsafeParts = []string{"http://", "https://", "@", "<", ">", "[", "]", "`"}

// Check는 items의 PR 번호를 근거로 갖는 문장만 남긴다. 번호가 실제 PR인지만 보고 문장의 내용은 확인하지 않는다.
func Check(items []Item, sentences []string) (kept []string, removed []Removed) {
	numbers := map[string]bool{}
	for _, item := range items {
		numbers[strconv.Itoa(item.Number)] = true
	}
	kept, removed = []string{}, []Removed{}
	for i, s := range sentences {
		if reason := reject(numbers, s); reason != "" {
			removed = append(removed, Removed{Index: i + 1, Reason: reason})
			continue
		}
		kept = append(kept, strings.TrimSpace(s))
	}
	return kept, removed
}

// reject는 s를 지우는 이유다. 남길 문장이면 ""다. 위에서부터 먼저 맞는 이유를 쓴다.
func reject(numbers map[string]bool, s string) string {
	trimmed := strings.TrimSpace(s)
	switch {
	case trimmed == "":
		return "empty"
	case utf8.RuneCountInString(s) > maxSentence:
		return "too_long"
	case unsafe(s):
		return "unsafe"
	case multipleSentences(trimmed):
		return "multiple_sentences"
	}
	refs := Reference.FindAllString(s, -1)
	if len(refs) == 0 {
		return "no_reference"
	}
	for _, ref := range refs {
		if !numbers[ref[1:]] {
			return "unknown_reference"
		}
	}
	return ""
}

func unsafe(s string) bool {
	lower := strings.ToLower(s)
	return strings.ContainsFunc(s, func(r rune) bool {
		// Cf는 U+202E 같은 서식 문자다. 화면에 보이는 글의 순서나 모양을 바꾼다.
		return unicode.In(r, unicode.Cc, unicode.Cf) || r == '\u2028' || r == '\u2029'
	}) ||
		slices.ContainsFunc(unsafeParts, func(part string) bool { return strings.Contains(lower, part) })
}

// multipleSentences는 마침표, 느낌표, 물음표 뒤에 공백과 다른 글자가 이어지는지 본다.
// s의 앞뒤 공백은 지운 상태여야 한다.
func multipleSentences(s string) bool {
	ended := false
	for _, r := range s {
		if ended && unicode.IsSpace(r) {
			return true
		}
		ended = r == '.' || r == '!' || r == '?'
	}
	return false
}
