// Package ghapi는 GitHub REST API를 읽기만 하는 클라이언트다.
package ghapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

const (
	httpTimeout  = 10 * time.Second
	maxRedirects = 10

	// MaxResponse는 응답 본문의 상한이다.
	MaxResponse = 8 << 20
)

// ErrNotFound는 API가 404를 돌려준 것이다. 토큰에 권한이 없는 자원도 404가 된다.
var ErrNotFound = errors.New("GitHub 자원이 없음")

// Client는 GitHub REST API 클라이언트다. GET만 하고 재시도하지 않는다.
type Client struct {
	base  *url.URL
	token string
	http  *http.Client
}

// New는 apiURL을 기준 주소로 쓰는 클라이언트를 만든다.
func New(apiURL, token string) (*Client, error) {
	base, err := url.Parse(strings.TrimSuffix(apiURL, "/"))
	if err != nil {
		return nil, err
	}
	if base.Scheme == "" || base.Host == "" {
		return nil, fmt.Errorf("API 주소 %q가 틀림", apiURL)
	}
	c := &Client{base: base, token: token}
	c.http = &http.Client{Timeout: httpTimeout, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		// Go는 하위 도메인으로 가는 리다이렉트에 Authorization을 그대로 싣는다.
		if len(via) >= maxRedirects {
			return errors.New("리다이렉트가 너무 많음")
		}
		return c.checkHost(req.URL)
	}}
	return c, nil
}

// checkHost는 토큰을 API 주소 밖으로 보내지 않게 막는다.
func (c *Client) checkHost(u *url.URL) error {
	if u.Scheme != c.base.Scheme || u.Host != c.base.Host {
		return fmt.Errorf("API 주소 밖의 요청 %q", u.Redacted())
	}
	return nil
}

// JSON은 target의 JSON을 out에 읽고 Link 헤더의 다음 페이지 주소를 돌려준다.
func (c *Client) JSON(ctx context.Context, target string, out any) (next string, err error) {
	body, header, err := c.get(ctx, target, "application/vnd.github+json")
	if err != nil {
		return "", err
	}
	if err := json.Unmarshal(body, out); err != nil {
		return "", fmt.Errorf("GET %s: %w", target, err)
	}
	return nextPage(header.Get("Link")), nil
}

// Raw는 기준 주소 아래 path의 본문을 raw 형식으로 읽는다. path는 "/"로 시작하고 이스케이프된 값이다.
func (c *Client) Raw(ctx context.Context, path string, query url.Values) ([]byte, error) {
	body, _, err := c.get(ctx, c.base.String()+path+"?"+query.Encode(), "application/vnd.github.raw+json")
	return body, err
}

func (c *Client) get(ctx context.Context, target, accept string) (_ []byte, _ http.Header, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, nil, err
	}
	// 다음 페이지 주소는 응답이 정한다.
	if err := c.checkHost(req.URL); err != nil {
		return nil, nil, err
	}
	req.Header.Set("Accept", accept)
	req.Header.Set("Authorization", "Bearer "+c.token)
	res, err := c.http.Do(req)
	if err != nil {
		return nil, nil, err
	}
	defer func() { err = errors.Join(err, res.Body.Close()) }()
	if res.StatusCode == http.StatusNotFound {
		return nil, nil, fmt.Errorf("GET %s: %s: %w", req.URL.Path, res.Status, ErrNotFound)
	}
	if res.StatusCode != http.StatusOK {
		return nil, nil, fmt.Errorf("GET %s: %s", req.URL.Path, res.Status)
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, MaxResponse+1))
	if err != nil {
		return nil, nil, fmt.Errorf("GET %s: %w", req.URL.Path, err)
	}
	if len(body) > MaxResponse {
		return nil, nil, fmt.Errorf("GET %s: 응답이 %d바이트를 넘음", req.URL.Path, MaxResponse)
	}
	return body, res.Header, nil
}

var nextLink = regexp.MustCompile(`<([^>]*)>;\s*rel="next"`)

func nextPage(link string) string {
	if m := nextLink.FindStringSubmatch(link); m != nil {
		return m[1]
	}
	return ""
}
