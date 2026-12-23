package compare

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/bot-loop/deploy-check/run"
)

const (
	maxRepeat      = 10
	requestTimeout = 30 * time.Second
	maxBody        = 1 << 20
)

// Config는 비교 한 번의 입력이다.
type Config struct {
	Primary, Secondary, Candidate string // http(s)://호스트[:포트]
	TargetVersion                 string
	Requests                      Requests
	Repeat                        int           // 1~10
	Timeout                       time.Duration // 전체 상한
	AllowWrites                   bool          // GET과 HEAD 외의 요청을 보냄
	Logs                          *LogConfig    // nil이면 로그를 비교하지 않음
}

// check는 요청을 보내기 전에 입력을 거부하고 primary, candidate, secondary 순서의 대상 주소를 돌려준다.
func (c Config) check() ([3]string, error) {
	var targets [3]string
	switch {
	case c.TargetVersion == "":
		return targets, fmt.Errorf("%w: target-version이 필요함", run.ErrInput)
	case len(c.Requests.Items) == 0:
		return targets, fmt.Errorf("%w: 요청이 없음", run.ErrInput)
	case c.Repeat < 1 || c.Repeat > maxRepeat:
		return targets, fmt.Errorf("%w: repeat는 1~%d이어야 함", run.ErrInput, maxRepeat)
	case c.Timeout <= 0:
		return targets, fmt.Errorf("%w: timeout은 0보다 커야 함", run.ErrInput)
	}
	// 기존 버전은 운영 데이터를 볼 수 있다.
	for _, r := range c.Requests.Items {
		if !c.AllowWrites && r.Method != http.MethodGet && r.Method != http.MethodHead {
			return targets, fmt.Errorf("%w: %s: %s 요청은 --allow-writes가 필요함", run.ErrInput, r.Name, r.Method)
		}
	}
	seen := map[string]bool{}
	for i, raw := range []string{c.Primary, c.Candidate, c.Secondary} {
		target, err := run.ParseTarget(raw)
		if err != nil {
			return targets, err
		}
		key := hostPort(target)
		// 새 버전 주소가 기존 버전 자리에 있으면 차이가 0건으로 나온다.
		if seen[key] {
			return targets, fmt.Errorf("%w: 세 대상의 호스트와 포트는 서로 달라야 함", run.ErrInput)
		}
		seen[key], targets[i] = true, target
	}
	if c.Logs != nil {
		return targets, c.Logs.check()
	}
	return targets, nil
}

// hostPort는 표기만 다른 같은 주소를 한 값으로 만든다.
// localhost, 127.0.0.1, ::1은 같게 보고, 그 밖의 이름과 IP가 같은 서버인지는 알 수 없다.
func hostPort(target string) string {
	u, _ := url.Parse(target) // ParseTarget이 돌려준 값
	host, port := strings.TrimSuffix(strings.ToLower(u.Hostname()), "."), u.Port()
	if ip, err := netip.ParseAddr(host); err == nil {
		host = ip.Unmap().String()
	}
	if host == "127.0.0.1" || host == "::1" {
		host = "localhost"
	}
	if port == "" {
		port = "80"
		if u.Scheme == "https" {
			port = "443"
		}
	}
	port = strings.TrimLeft(port, "0") // 01001과 1001은 같은 포트다.
	return net.JoinHostPort(host, port)
}

// Run은 요청마다 primary, candidate, secondary 순서로 Repeat번 보내고 비교한다.
// Logs가 있으면 그동안 늘어난 로그의 종류도 비교한다.
// 오류는 run.ErrInput만 돌려주고 요청과 로그 읽기의 실패는 판정으로 나온다.
func Run(ctx context.Context, c Config) (Report, error) {
	targets, err := c.check()
	if err != nil {
		return Report{}, err
	}
	runCtx, cancel := context.WithTimeout(ctx, c.Timeout)
	defer cancel()
	client := &http.Client{
		// 프록시를 거치지 않고, 다른 곳의 응답을 대상의 응답으로 비교하지 않게 리다이렉트를 따라가지 않는다.
		Transport:     &http.Transport{Proxy: nil, DisableKeepAlives: true},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}

	report := Report{
		SchemaVersion:  1,
		Service:        c.Requests.Service,
		TargetVersion:  c.TargetVersion,
		RequestsDigest: c.Requests.Digest,
		Repeat:         c.Repeat,
		StartedAt:      time.Now().UTC(),
		Requests:       []RequestResult{},
	}
	var marks logMarks
	if c.Logs != nil {
		// 로그를 읽지 못할 비교는 요청을 보내지 않는다.
		if marks, err = markLogs(*c.Logs); err != nil {
			logs := newLogReport(c.Logs.Field)
			logs.Verdict, logs.Reason = run.Undecidable, run.LogUnreadable
			return finish(report, &logs), nil
		}
	}
	for _, req := range c.Requests.Items {
		t := newTally()
		var failed error
		for i := 0; i < c.Repeat && failed == nil; i++ {
			var got [3]facts
			var limit error
			for j, target := range targets {
				var err error
				got[j], err = send(runCtx, client, target, req)
				// 연결 실패가 상한 초과보다 앞선 판정이라 상한을 넘겨도 나머지 대상에 보낸다.
				if errors.Is(err, errResponseLimit) {
					limit = err
				} else if err != nil {
					failed = err
					break
				}
			}
			if failed == nil {
				failed = limit
			}
			if failed == nil {
				t.add(got[0], got[2], got[1])
			}
		}
		s := t.summary()
		res := RequestResult{
			Name: req.Name, Method: req.Method, Path: req.Path,
			Compared: s.compared, Noise: s.noise, Differences: s.differences,
		}
		res.Verdict, res.Reason = judge(failed, t, s)
		// 상한이나 취소로 끊긴 요청은 대상의 오류와 구분한다.
		if res.Reason == run.RequestError {
			if reason := interrupted(ctx, runCtx); reason != "" {
				res.Reason = reason
			}
		}
		if res.Reason == run.RequestError {
			res.Cause = causeOf(failed)
		}
		report.Requests = append(report.Requests, res)
	}
	if c.Logs == nil {
		return finish(report, nil), nil
	}
	select {
	case <-time.After(c.Logs.Settle):
	case <-runCtx.Done():
	}
	logs := newLogReport(c.Logs.Field)
	// 끊긴 비교는 로그가 다 쓰였다고 볼 수 없다.
	if reason := interrupted(ctx, runCtx); reason != "" {
		logs.Verdict, logs.Reason = run.Undecidable, reason
	} else {
		logs = compareLogs(*c.Logs, marks)
	}
	return finish(report, &logs), nil
}

// interrupted는 비교가 취소나 전체 상한으로 끊긴 이유를 돌려준다. 끊기지 않았으면 빈 값이다.
func interrupted(ctx, runCtx context.Context) run.Reason {
	switch {
	case ctx.Err() != nil:
		return run.Cancelled
	case runCtx.Err() != nil:
		return run.Timeout
	}
	return ""
}

// finish는 응답과 로그의 판정을 합쳐 보고를 마친다.
func finish(report Report, logs *LogReport) Report {
	verdicts := report.Requests
	if logs != nil {
		report.Logs = logs
		verdicts = append(slices.Clone(verdicts), RequestResult{Verdict: logs.Verdict, Reason: logs.Reason})
	}
	report.Verdict, report.Reason = overall(verdicts)
	report.FinishedAt = time.Now().UTC()
	return report
}

// judge는 위에서부터 먼저 맞는 규칙으로 요청의 판정을 정한다.
func judge(failed error, t *tally, s summary) (run.Verdict, run.Reason) {
	switch {
	case errors.Is(failed, errResponseLimit):
		return run.Undecidable, run.ResponseLimit
	case failed != nil:
		return run.Undecidable, run.RequestError
	case t.noise[partKey{"status", partType}] || t.noise[partKey{"status", partValue}]:
		return run.Undecidable, run.BaselineNoisy
	case len(s.differences) > 0:
		return run.Fail, ""
	case s.hasBody && s.bodyCompared == 0:
		return run.Undecidable, run.NoComparable
	}
	return run.Pass, ""
}

// send는 요청 하나를 보내고 응답을 사실로 바꾼다.
func send(ctx context.Context, client *http.Client, target string, r Request) (_ facts, err error) {
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	var body io.Reader
	if r.Body != nil {
		body = bytes.NewReader(r.Body)
	}
	req, err := http.NewRequestWithContext(ctx, r.Method, target+r.Path, body)
	if err != nil {
		return nil, err
	}
	if r.Body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for name, value := range r.Headers {
		req.Header.Set(name, value)
	}
	res, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, res.Body.Close()) }()
	data, err := io.ReadAll(io.LimitReader(res.Body, maxBody+1))
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errBodyRead, err)
	}
	if len(data) > maxBody {
		return nil, errResponseLimit
	}
	return factsOf(res.StatusCode, res.Header.Get("Content-Type"), data)
}
