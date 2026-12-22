// Package runid는 확인 실행 하나의 id를 만든다. Job 이름과 DB 이름에 쓴다.
package runid

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strconv"
)

const size = 8 // 바이트

// ID는 소문자 16진 16자다.
type ID string

// New는 임의 id를 만든다.
func New() (ID, error) {
	var b [size]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return ID(hex.EncodeToString(b[:])), nil
}

// Derive는 같은 값들에 같은 id를 준다. 값마다 바이트 길이를 앞에 붙여 경계를 구분한다.
func Derive(parts ...string) ID {
	h := sha256.New()
	for _, p := range parts {
		h.Write([]byte(strconv.Itoa(len(p)) + ":" + p))
	}
	return ID(hex.EncodeToString(h.Sum(nil)[:size]))
}

// Parse는 s가 id 형식인지 본다.
func Parse(s string) (ID, error) {
	b, err := hex.DecodeString(s)
	if err != nil || len(b) != size || hex.EncodeToString(b) != s {
		return "", errors.New("run id는 소문자 16진 16자여야 함")
	}
	return ID(s), nil
}
