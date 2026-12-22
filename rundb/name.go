// Package rundb는 실행별 Postgres 논리 DB를 템플릿에서 만들고 지운다.
package rundb

import (
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"time"

	"github.com/bot-loop/deploy-check/runid"
)

// Name은 dcrun_<UTC 시각 14자리>_<run_id> 모양의 DB 이름이다.
type Name string

const (
	prefix     = "dcrun_"
	timeLayout = "20060102150405"
	// namePattern은 SQL의 ~ 연산에도 쓴다.
	namePattern = `^dcrun_[0-9]{14}_[0-9a-f]{16}$`
)

var (
	nameRule     = regexp.MustCompile(namePattern)
	templateRule = regexp.MustCompile(`^[a-z][a-z0-9_]{0,62}$`)
)

// NewName은 at과 id로 이름을 만든다. at은 DB 서버의 시각이어야 정리할 때 같은 시계로 비교된다.
func NewName(at time.Time, id runid.ID) Name {
	return Name(prefix + at.UTC().Format(timeLayout) + "_" + string(id))
}

// ParseName은 이름 규칙에 맞는 값만 받는다. 삭제와 정리는 이 검사를 통과한 이름만 다룬다.
func ParseName(s string) (Name, error) {
	if !nameRule.MatchString(s) {
		return "", fmt.Errorf("DB 이름 규칙 밖: %q", s)
	}
	if _, err := time.Parse(timeLayout, s[len(prefix):len(prefix)+len(timeLayout)]); err != nil {
		return "", fmt.Errorf("DB 이름의 시각이 틀림: %q", s)
	}
	return Name(s), nil
}

// CreatedAt은 이름에 적힌 시각이다. 규칙 밖의 이름이면 0 값이다.
func (n Name) CreatedAt() time.Time {
	if _, err := ParseName(string(n)); err != nil {
		return time.Time{}
	}
	at, _ := time.Parse(timeLayout, string(n)[len(prefix):len(prefix)+len(timeLayout)])
	return at
}

// CheckTemplate은 템플릿 이름을 검사한다.
func CheckTemplate(template string) error {
	if !templateRule.MatchString(template) {
		return fmt.Errorf("템플릿 이름은 %s 이어야 함: %q", templateRule, template)
	}
	return nil
}

// RunURL은 raw의 DB 이름만 n으로 바꾼다.
func RunURL(raw string, n Name) (string, error) {
	u, err := url.Parse(raw)
	// 입력에 비밀번호가 있을 수 있어 오류 문구에 원문을 싣지 않는다.
	if err != nil || (u.Scheme != "postgres" && u.Scheme != "postgresql") {
		return "", errors.New("접속 URL은 postgres://... 형식이어야 함")
	}
	// 쿼리의 dbname, database는 경로의 DB 이름을 덮어쓴다.
	q := u.Query()
	q.Del("dbname")
	q.Del("database")
	u.RawQuery = q.Encode()
	u.Path, u.RawPath = "/"+string(n), ""
	return u.String(), nil
}
