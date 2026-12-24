package neutral_test

import (
	"bytes"
	"errors"
	"io"
	"testing"

	"github.com/bot-loop/deploy-check/internal/neutral"
	"github.com/bot-loop/deploy-check/internal/neutral/neutraltest"
)

func TestText(t *testing.T) {
	for in, want := range map[string]string{
		"plain\ntext":             "plain\ntext",
		"a ##[error]b":            "a ## [error]b",
		"::error::a":              ": :error::a",
		"a\n::error::b":           "a\n: :error::b",
		"a\r::error::b":           "a\n: :error::b",
		"a\r\n::error::b":         "a\n: :error::b",
		"a\n\n::error::b":         "a\n\n: :error::b",
		"a\n \t::error::b":        "a\n \t: :error::b",
		"a\n\v\f::error::b":       "a\n\v\f: :error::b",
		"a\n\u0085\u00a0::b::":    "a\n\u0085\u00a0: :b::",
		"a\n\u2028\u3000::b::":    "a\n\u2028\u3000: :b::",
		"::a::\n::b::":            ": :a::\n: :b::",
		"std::string, [::1]:8080": "std::string, [::1]:8080",
	} {
		if got := neutral.Text(in); got != want {
			t.Errorf("Text(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestWriter(t *testing.T) {
	var out bytes.Buffer
	if n, err := (neutral.Writer{W: &out}).Write([]byte(neutraltest.CommandText)); n != len(neutraltest.CommandText) || err != nil {
		t.Errorf("n = %d, err = %v", n, err)
	}
	neutraltest.Check(t, out.String())

	r, w := io.Pipe()
	want := errors.New("closed")
	if err := r.CloseWithError(want); err != nil {
		t.Fatal(err)
	}
	if n, err := (neutral.Writer{W: w}).Write([]byte("x")); n != 0 || !errors.Is(err, want) {
		t.Errorf("n = %d, err = %v", n, err)
	}
}
