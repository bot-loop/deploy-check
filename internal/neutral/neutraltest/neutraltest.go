// Package neutraltest는 출력에 CI 로그 명령이 남았는지 테스트에서 확인한다.
package neutraltest

import (
	"bytes"
	"log"
	"regexp"
	"strings"
	"testing"
	"unicode"
)

// CommandText는 "##["와 줄바꿈 뒤 "::"가 든 문구다. 파일 이름으로도 쓴다.
const CommandText = "x ##[error]a\n::error::b"

// Check는 러너처럼 줄을 나눠 명령으로 읽힐 줄이 없는지, CommandText의 두 문구가 바뀐 채 남았는지 본다.
func Check(t *testing.T, output string) {
	t.Helper()
	for _, line := range regexp.MustCompile(`\r\n|\r|\n`).Split(output, -1) {
		if strings.Contains(line, "##[") || strings.HasPrefix(strings.TrimLeftFunc(line, unicode.IsSpace), "::") {
			t.Errorf("명령으로 읽히는 줄 %q\n출력 = %q", line, output)
		}
	}
	if !strings.Contains(output, "x ## [error]a\n: :error::b") {
		t.Errorf("바뀐 문구가 없음: 출력 = %q", output)
	}
}

// CaptureLog는 테스트가 끝날 때까지 표준 로거의 출력을 모은다. 병렬 테스트에서는 쓰지 않는다.
func CaptureLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var out bytes.Buffer
	previous := log.Writer()
	log.SetOutput(&out)
	t.Cleanup(func() { log.SetOutput(previous) })
	return &out
}
