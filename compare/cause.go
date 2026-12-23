package compare

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"net/http"
	"syscall"
)

// request_error의 원인. 오류 문구에는 대상이 정한 글과 주소가 섞이므로 정해 둔 값만 보고에 싣는다.
const (
	causeRefused  = "connection_refused"
	causeDNS      = "dns"
	causeTLS      = "tls"
	causeTimeout  = "timeout"
	causeBodyRead = "body_read"
	causeOther    = "other"
)

var errBodyRead = errors.New("response body")

// causeOf는 send의 오류를 원인으로 나눈다.
func causeOf(err error) string {
	var (
		dns     *net.DNSError
		netErr  net.Error
		op      *net.OpError
		badCert *tls.CertificateVerificationError
		record  tls.RecordHeaderError
	)
	switch {
	case errors.As(err, &dns):
		return causeDNS
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &netErr) && netErr.Timeout():
		return causeTimeout
	case errors.Is(err, syscall.ECONNREFUSED):
		return causeRefused
	case errors.As(err, &badCert), errors.As(err, &record), errors.Is(err, http.ErrSchemeMismatch),
		// 상대가 보낸 TLS 경고와 이쪽의 TLS 오류는 타입이 공개돼 있지 않다.
		errors.As(err, &op) && (op.Op == "remote error" || op.Op == "local error"):
		return causeTLS
	case errors.Is(err, errBodyRead):
		return causeBodyRead
	}
	return causeOther
}
