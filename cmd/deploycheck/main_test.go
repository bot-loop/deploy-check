package main

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

func TestDispatchUsage(t *testing.T) {
	for _, args := range [][]string{nil, {"lint"}, {"--suite", "x"}} {
		var stdout, stderr bytes.Buffer
		if code := dispatch(context.Background(), args, &stdout, &stderr); code != exitUsage {
			t.Errorf("%q: code = %d", args, code)
		}
		if !strings.Contains(stderr.String(), "usage:") || stdout.Len() != 0 {
			t.Errorf("%q: stdout = %q, stderr = %q", args, &stdout, &stderr)
		}
	}
}
