package compare

import (
	"cmp"
	"maps"
	"slices"
	"strings"
)

const (
	partType  = "type"
	partValue = "value"
)

type partKey struct{ field, part string }

// tally는 요청 하나의 반복 결과를 모은다.
type tally struct {
	fields map[string]bool
	noise  map[partKey]bool
	diffs  map[partKey]*Difference // 잡음이 아닌 반복에서 새 버전만 달랐던 부분. 잡음이면 결과에서 뺀다
}

func newTally() *tally {
	return &tally{fields: map[string]bool{}, noise: map[partKey]bool{}, diffs: map[partKey]*Difference{}}
}

// add는 반복 한 번의 세 응답을 타입과 값으로 나눠 비교한다.
func (t *tally) add(primary, secondary, candidate facts) {
	for _, f := range []facts{primary, secondary, candidate} {
		for field := range f {
			t.fields[field] = true
		}
	}
	// 앞 반복에서만 나온 필드는 이번에 셋 다 absent라 차이가 없다.
	for field := range t.fields {
		p, s, c := primary.get(field), secondary.get(field), candidate.get(field)
		t.part(partKey{field, partType}, p.typ, s.typ, c.typ)
		t.part(partKey{field, partValue}, p.value, s.value, c.value)
	}
}

func (t *tally) part(k partKey, primary, secondary, candidate string) {
	switch {
	case primary != secondary:
		t.noise[k] = true
	case candidate != primary:
		if d := t.diffs[k]; d != nil {
			d.Seen++
			return
		}
		t.diffs[k] = &Difference{
			Field: k.field, Part: k.part, Seen: 1,
			Primary: primary, Secondary: secondary, Candidate: candidate,
		}
	}
}

type summary struct {
	noise        []string
	differences  []Difference
	compared     int  // 잡음이 아닌 사실의 수
	hasBody      bool // 본문을 낸 응답이 있음
	bodyCompared int  // compared 가운데 본문 사실
}

func (t *tally) summary() summary {
	s := summary{noise: []string{}, differences: []Difference{}}
	for field := range t.fields {
		body := field == "body" || strings.HasPrefix(field, "body:")
		s.hasBody = s.hasBody || body
		if t.noise[partKey{field, partType}] || t.noise[partKey{field, partValue}] {
			continue
		}
		s.compared++
		if body {
			s.bodyCompared++
		}
	}
	// 필드 이름은 대상이 정하므로 보고에서 자른다. 순서가 흔들리지 않게 자르기 전 이름으로 정렬한다.
	for _, k := range slices.SortedFunc(maps.Keys(t.noise), func(a, b partKey) int {
		return cmp.Or(cmp.Compare(a.field, b.field), cmp.Compare(a.part, b.part))
	}) {
		s.noise = append(s.noise, clip(k.field)+" "+k.part)
	}
	for k, d := range t.diffs {
		if t.noise[k] {
			continue
		}
		d.Primary, d.Secondary, d.Candidate = clip(d.Primary), clip(d.Secondary), clip(d.Candidate)
		s.differences = append(s.differences, *d)
	}
	slices.SortFunc(s.differences, func(a, b Difference) int {
		return cmp.Or(cmp.Compare(a.Field, b.Field), cmp.Compare(a.Part, b.Part))
	})
	for i := range s.differences {
		s.differences[i].Field = clip(s.differences[i].Field)
	}
	return s
}
