package compare

import (
	"slices"
	"strings"
	"testing"
)

func body(t *testing.T, body string) facts { return mustFacts(t, 200, "application/json", body) }

// compareOnce는 반복 한 번의 비교 결과다.
func compareOnce(t *testing.T, primary, secondary, candidate string) summary {
	t.Helper()
	tl := newTally()
	tl.add(body(t, primary), body(t, secondary), body(t, candidate))
	return tl.summary()
}

func TestDiffNoise(t *testing.T) {
	s := compareOnce(t, `{"now":"a","n":1}`, `{"now":"b","n":1}`, `{"now":"c","n":1}`)
	if len(s.differences) != 0 || !slices.Equal(s.noise, []string{"body:/now value"}) {
		t.Fatalf("differences = %v, noise = %v", s.differences, s.noise)
	}
	// status, content-type, body:, body:/n
	if s.compared != 4 || s.bodyCompared != 2 {
		t.Fatalf("compared = %d, body = %d", s.compared, s.bodyCompared)
	}
}

func TestDiffCandidateOnly(t *testing.T) {
	s := compareOnce(t, `{"total":3}`, `{"total":3}`, `{"total":4}`)
	want := []Difference{{Field: "body:/total", Part: "value", Seen: 1, Primary: "3", Secondary: "3", Candidate: "4"}}
	if !slices.Equal(s.differences, want) || len(s.noise) != 0 {
		t.Fatalf("differences = %+v, noise = %v", s.differences, s.noise)
	}

	added := compareOnce(t, `{}`, `{}`, `{"new":1}`)
	for _, d := range added.differences {
		if d.Field != "body:/new" || d.Primary != "absent" || d.Secondary != "absent" {
			t.Errorf("추가된 필드 = %+v", d)
		}
	}
	if len(added.differences) != 2 {
		t.Fatalf("differences = %+v", added.differences)
	}
}

func TestDiffTypeOnly(t *testing.T) {
	s := compareOnce(t, `{"id":1}`, `{"id":1}`, `{"id":"1"}`)
	want := []Difference{{
		Field: "body:/id", Part: "type", Seen: 1, Primary: "number", Secondary: "number", Candidate: "string",
	}}
	if !slices.Equal(s.differences, want) {
		t.Fatalf("differences = %+v", s.differences)
	}
}

func TestDiffMissingNoisyField(t *testing.T) {
	s := compareOnce(t, `{"now":"a"}`, `{"now":"b"}`, `{}`)
	want := []Difference{{
		Field: "body:/now", Part: "type", Seen: 1, Primary: "string", Secondary: "string", Candidate: "absent",
	}}
	if !slices.Equal(s.differences, want) {
		t.Fatalf("differences = %+v", s.differences)
	}
}

// 한 번이라도 잡음이면 앞뒤 반복의 차이도 보고하지 않는다.
func TestDiffNoiseInOneRepeat(t *testing.T) {
	for _, noisyAt := range []int{0, 1, 2} {
		tl := newTally()
		for i := range 3 {
			secondary := `{"a":1}`
			if i == noisyAt {
				secondary = `{"a":2}`
			}
			tl.add(body(t, `{"a":1}`), body(t, secondary), body(t, `{"a":3}`))
		}
		s := tl.summary()
		if len(s.differences) != 0 || !slices.Equal(s.noise, []string{"body:/a value"}) {
			t.Errorf("%d번째: differences = %+v, noise = %v", noisyAt, s.differences, s.noise)
		}
	}
}

func TestDiffSeen(t *testing.T) {
	tl := newTally()
	for _, candidate := range []string{`{"a":1}`, `{"a":2,"b":true}`, `{"a":3}`} {
		tl.add(body(t, `{"a":1}`), body(t, `{"a":1}`), body(t, candidate))
	}
	got := tl.summary().differences
	want := []Difference{
		{Field: "body:/a", Part: "value", Seen: 2, Primary: "1", Secondary: "1", Candidate: "2"},
		{Field: "body:/b", Part: "type", Seen: 1, Primary: "absent", Secondary: "absent", Candidate: "bool"},
		{Field: "body:/b", Part: "value", Seen: 1, Primary: "absent", Secondary: "absent", Candidate: "true"},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("differences = %+v", got)
	}
}

// 앞 반복에만 있던 필드가 뒤 반복에서 셋 다 없으면 차이도 잡음도 아니다.
func TestDiffFieldInSomeRepeats(t *testing.T) {
	tl := newTally()
	tl.add(body(t, `{"a":1}`), body(t, `{"a":1}`), body(t, `{"a":1}`))
	tl.add(body(t, `{}`), body(t, `{}`), body(t, `{}`))
	if s := tl.summary(); len(s.differences) != 0 || len(s.noise) != 0 {
		t.Fatalf("differences = %+v, noise = %v", s.differences, s.noise)
	}
}

func TestDiffClip(t *testing.T) {
	long := strings.Repeat("가", maxReportValue)
	s := compareOnce(t, `"`+long+`"`, `"`+long+`"`, `"`+long+`나"`)
	if len(s.differences) != 1 {
		t.Fatalf("differences = %+v", s.differences)
	}
	// 잘리기 전 값으로 비교하고 보고의 값만 자른다.
	if d := s.differences[0]; d.Primary != long || d.Candidate != long+clipped {
		t.Fatalf("difference = %+v", d)
	}
}

func TestDiffClipFieldName(t *testing.T) {
	name := strings.Repeat("가", maxReportValue)
	one, two := `{"`+name+`":1,"`+name+`n":1}`, `{"`+name+`":1,"`+name+`n":2}`
	want := clip("body:/" + name)
	s := compareOnce(t, one, one, `{"`+name+`":2,"`+name+`n":1}`)
	if len(s.differences) != 1 || s.differences[0].Field != want {
		t.Fatalf("differences = %+v", s.differences)
	}
	if s = compareOnce(t, one, two, one); len(s.noise) != 1 || s.noise[0] != want+" value" {
		t.Fatalf("noise = %q", s.noise)
	}
}
