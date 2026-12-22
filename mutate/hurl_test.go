//go:build hurl

package mutate

import (
	"context"
	"testing"

	"github.com/bot-loop/deploy-check/run"
)

// testdata/suite/demo의 time.hurl에는 duration 단언이 없어 delay-time 하나만 놓친다.
func TestHurlMeasure(t *testing.T) {
	report, err := Measure(context.Background(), "testdata/suite/demo", "hurl", run.Run)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range report.Rows {
		want := Detected
		if row.Mutation.Name == "delay-time" {
			want = Missed
		}
		if row.Outcome != want || (want == Detected && row.Evidence == "") {
			t.Errorf("row = %+v", row)
		}
	}
	if missed, decided := report.FalsePass(); missed != 1 || decided != 21 {
		t.Fatalf("missed = %d, decided = %d", missed, decided)
	}
}
