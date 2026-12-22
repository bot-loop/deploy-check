package run

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode"
)

const (
	probeInterval = time.Second
	probeTimeout  = 5 * time.Second
	probeMatches  = 3
	maxSeen       = 128
)

// Probe는 대상이 기대한 버전으로 응답하는지 확인하는 방법이다.
type Probe struct {
	Path   string        // "/"로 시작
	Header string        // 버전을 싣는 응답 헤더
	Want   string        // 기대한 버전
	Wait   time.Duration // 기대한 버전이 나올 때까지 기다리는 상한
}

// Check는 Probe의 값이 빠졌거나 틀렸는지 본다.
func (p Probe) Check() error {
	switch {
	case !strings.HasPrefix(p.Path, "/"):
		return fmt.Errorf("%w: version-path는 /로 시작해야 함", ErrInput)
	case p.Header == "" || p.Want == "":
		return fmt.Errorf("%w: version-header와 기대 버전이 필요함", ErrInput)
	case p.Wait <= 0:
		return fmt.Errorf("%w: version-wait는 0보다 커야 함", ErrInput)
	}
	return nil
}

var probeClient = &http.Client{
	// 프록시를 거치지 않고, 다른 곳의 응답을 대상의 버전으로 읽지 않게 리다이렉트를 따라가지 않는다.
	Transport:     &http.Transport{Proxy: nil, DisableKeepAlives: true},
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

// read는 대상이 지금 알려 주는 버전을 읽는다. 상태 코드는 보지 않는다.
func (p Probe) read(ctx context.Context, target string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target+p.Path, nil)
	if err != nil {
		return "", err
	}
	res, err := probeClient.Do(req)
	if err != nil {
		return "", err
	}
	if err := res.Body.Close(); err != nil {
		return "", err
	}
	return res.Header.Get(p.Header), nil
}

// seen은 마지막으로 본 값이나 요청 오류를 detail에 남길 문구로 만든다.
func seen(value string, err error) string {
	prefix, text := "마지막으로 본 버전: ", value
	if err != nil {
		prefix, text = "버전 요청 실패: ", err.Error()
	}
	text = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, strings.ToValidUTF8(text, ""))
	if r := []rune(text); len(r) > maxSeen {
		text = string(r[:maxSeen])
	}
	return prefix + text
}

var errVersion = errors.New("version mismatch")

// wait는 Want가 연속 probeMatches번 나올 때까지 기다린다.
// 상한이 지나면 errVersion과 마지막으로 본 값을 돌려준다.
func (p Probe) wait(ctx context.Context, target string) (string, error) {
	waitCtx, cancel := context.WithTimeout(ctx, p.Wait)
	defer cancel()
	tick := time.NewTicker(probeInterval)
	defer tick.Stop()
	matches, last := 0, seen("", nil)
	for {
		value, err := p.read(waitCtx, target)
		// 상한이 끊은 요청의 오류로 앞에서 본 값을 덮지 않는다.
		if waitCtx.Err() == nil {
			last = seen(value, err)
			if err == nil && value == p.Want {
				matches++
			} else {
				matches = 0
			}
			if matches == probeMatches {
				return "", nil
			}
		}
		select {
		case <-waitCtx.Done():
			if ctx.Err() != nil {
				return "", ctx.Err()
			}
			return last, errVersion
		case <-tick.C:
		}
	}
}
