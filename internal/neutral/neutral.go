// Package neutral은 바깥에서 온 문구를 CI 러너가 로그 명령으로 읽지 않게 바꾼다.
package neutral

import (
	"io"
	"regexp"
	"strings"
)

// 러너는 CR도 줄 끝으로 읽고, "##["는 줄 어디에서나, "::"는 앞 공백을 뗀 줄 머리에서만 명령으로 읽는다.
var (
	commandMarks = strings.NewReplacer("\r\n", "\n", "\r", "\n", "##[", "## [")
	lineCommand  = regexp.MustCompile(`(?m)^([\s\v\x{85}\p{Z}]*)::`)
)

// Marks는 줄 끝을 LF로 맞추고 "##["만 바꾼다. 줄마다 머리말을 붙여 쓰는 문구에 쓴다.
func Marks(text string) string {
	return commandMarks.Replace(text)
}

// Text는 Marks에 더해 줄 머리의 "::"를 ": :"로 바꾼다.
func Text(text string) string {
	return lineCommand.ReplaceAllString(Marks(text), "$1: :")
}

// Writer는 쓰기마다 Text를 거친다. flag 패키지가 오류 하나를 한 번에 쓰므로 나뉜 문구는 잇지 않는다.
type Writer struct{ W io.Writer }

func (n Writer) Write(p []byte) (int, error) {
	if _, err := io.WriteString(n.W, Text(string(p))); err != nil {
		return 0, err
	}
	return len(p), nil
}
