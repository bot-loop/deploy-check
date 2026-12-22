package demo

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"
)

// Kind는 돌연변이의 종류다.
type Kind string

const (
	KindStatus Kind = "status" // 상태 코드 변경
	KindField  Kind = "field"  // 응답 필드 하나 누락
	KindDelay  Kind = "delay"  // 응답 전 1500ms 대기
)

// Case는 돌연변이를 넣는 응답 하나다.
type Case string

const (
	caseHealth       Case = "health"
	caseItems        Case = "items"
	caseItem         Case = "item"
	caseItemMissing  Case = "item-missing"
	caseOrder        Case = "order"
	caseOrderInvalid Case = "order-invalid"
	caseTime         Case = "time"
)

// Mutation의 이름은 "<kind>-<case>"다. 빈 값은 돌연변이 없음이다.
type Mutation struct {
	Name string
	Kind Kind
	Case Case
}

// MutationDelay는 delay 돌연변이가 응답 전에 기다리는 시간이다.
const MutationDelay = 1500 * time.Millisecond

// faults는 Case마다 status 돌연변이가 바꿀 상태 코드와 field 돌연변이가 뺄 필드다.
var faults = []struct {
	c      Case
	status int
	field  string
}{
	{caseHealth, http.StatusInternalServerError, "status"},
	{caseItems, http.StatusInternalServerError, "total"},
	{caseItem, http.StatusInternalServerError, "price"},
	{caseItemMissing, http.StatusOK, "error"},
	{caseOrder, http.StatusInternalServerError, "order_id"},
	{caseOrderInvalid, http.StatusCreated, "error"},
	{caseTime, http.StatusInternalServerError, "now"},
}

// Mutations는 모든 Kind와 Case의 조합을 고정된 순서로 돌려준다.
func Mutations() []Mutation {
	var ms []Mutation
	for _, k := range []Kind{KindStatus, KindField, KindDelay} {
		for _, f := range faults {
			ms = append(ms, Mutation{Name: string(k) + "-" + string(f.c), Kind: k, Case: f.c})
		}
	}
	return ms
}

// ParseMutation은 이름을 Mutation으로 바꾼다. 빈 이름은 빈 값이고 모르는 이름은 오류다.
func ParseMutation(name string) (Mutation, error) {
	if name == "" {
		return Mutation{}, nil
	}
	ms := Mutations()
	if i := slices.IndexFunc(ms, func(m Mutation) bool { return m.Name == name }); i >= 0 {
		return ms[i], nil
	}
	names := make([]string, len(ms))
	for i, m := range ms {
		names[i] = m.Name
	}
	return Mutation{}, fmt.Errorf("unknown mutation %q (available: %s)", name, strings.Join(names, ", "))
}
