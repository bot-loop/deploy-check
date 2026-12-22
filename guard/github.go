package guard

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	httpTimeout = 10 * time.Second
	maxResponse = 8 << 20
)

// Client는 저장소 하나를 읽는 GitHub REST API 클라이언트다. 재시도하지 않는다.
type Client struct {
	base  *url.URL
	repo  string
	token string
	http  *http.Client
}

var _ API = (*Client)(nil)

// NewClient는 apiURL의 repo("소유자/저장소")를 읽는 클라이언트를 만든다.
func NewClient(apiURL, repo, token string) (*Client, error) {
	base, err := url.Parse(strings.TrimSuffix(apiURL, "/"))
	if err != nil {
		return nil, err
	}
	if base.Scheme == "" || base.Host == "" {
		return nil, fmt.Errorf("API 주소 %q가 틀림", apiURL)
	}
	return &Client{base: base, repo: repo, token: token, http: &http.Client{Timeout: httpTimeout}}, nil
}

// get은 target의 JSON을 out에 읽고 Link 헤더의 다음 페이지 주소를 돌려준다.
func (c *Client) get(ctx context.Context, target string, out any) (next string, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return "", err
	}
	// 다음 페이지 주소는 응답이 정한다. 토큰은 API 주소 밖으로 보내지 않는다.
	if req.URL.Scheme != c.base.Scheme || req.URL.Host != c.base.Host {
		return "", fmt.Errorf("API 주소 밖의 요청 %q", target)
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("Authorization", "Bearer "+c.token)
	res, err := c.http.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { err = errors.Join(err, res.Body.Close()) }()
	if res.StatusCode != http.StatusOK {
		return "", fmt.Errorf("GET %s: %s", req.URL.Path, res.Status)
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, maxResponse+1))
	if err != nil {
		return "", fmt.Errorf("GET %s: %w", req.URL.Path, err)
	}
	if len(body) > maxResponse {
		return "", fmt.Errorf("GET %s: 응답이 %d바이트를 넘음", req.URL.Path, maxResponse)
	}
	if err := json.Unmarshal(body, out); err != nil {
		return "", fmt.Errorf("GET %s: %w", req.URL.Path, err)
	}
	return nextPage(res.Header.Get("Link")), nil
}

var nextLink = regexp.MustCompile(`<([^>]*)>;\s*rel="next"`)

func nextPage(link string) string {
	if m := nextLink.FindStringSubmatch(link); m != nil {
		return m[1]
	}
	return ""
}

type user struct {
	Login string `json:"login"`
	Type  string `json:"type"`
}

// PullRequest는 PR의 작성자, head, 라벨을 읽는다.
func (c *Client) PullRequest(ctx context.Context, number int) (PullRequest, error) {
	var body struct {
		Number int  `json:"number"`
		User   user `json:"user"`
		Head   struct {
			SHA  string `json:"sha"`
			Ref  string `json:"ref"`
			Repo *struct {
				FullName string `json:"full_name"`
			} `json:"repo"`
		} `json:"head"`
		Labels []struct {
			Name string `json:"name"`
		} `json:"labels"`
	}
	target := c.base.String() + "/repos/" + c.repo + "/pulls/" + strconv.Itoa(number)
	if _, err := c.get(ctx, target, &body); err != nil {
		return PullRequest{}, err
	}
	pr := PullRequest{Number: body.Number, Author: body.User.Login, HeadSHA: body.Head.SHA, HeadRef: body.Head.Ref}
	if body.Head.Repo != nil {
		pr.HeadRepo = body.Head.Repo.FullName
	}
	for _, l := range body.Labels {
		pr.Labels = append(pr.Labels, l.Name)
	}
	return pr, nil
}

// LastPush는 저장소 활동 API에서 브랜치의 가장 최근 활동 하나를 읽는다.
func (c *Client) LastPush(ctx context.Context, repo, ref string) (Push, error) {
	var body []struct {
		After     string    `json:"after"`
		Timestamp time.Time `json:"timestamp"`
		Actor     user      `json:"actor"`
	}
	query := url.Values{"ref": {"refs/heads/" + ref}, "per_page": {"1"}}
	if _, err := c.get(ctx, c.base.String()+"/repos/"+repo+"/activity?"+query.Encode(), &body); err != nil {
		return Push{}, err
	}
	if len(body) == 0 {
		return Push{}, fmt.Errorf("%q의 %q 브랜치 활동이 없음", repo, ref)
	}
	return Push{SHA: body[0].After, Actor: body[0].Actor.Login, At: body[0].Timestamp}, nil
}

// LabelEvents는 이슈 이벤트를 마지막 페이지까지 읽어 label의 labeled·unlabeled만 돌려준다.
func (c *Client) LabelEvents(ctx context.Context, number int, label string) ([]LabelEvent, error) {
	var out []LabelEvent
	target := c.base.String() + "/repos/" + c.repo + "/issues/" + strconv.Itoa(number) + "/events?per_page=100"
	for target != "" {
		var page []struct {
			ID    int64  `json:"id"`
			Event string `json:"event"`
			Actor user   `json:"actor"`
			Label struct {
				Name string `json:"name"`
			} `json:"label"`
			CreatedAt time.Time        `json:"created_at"`
			ViaApp    *json.RawMessage `json:"performed_via_github_app"`
		}
		next, err := c.get(ctx, target, &page)
		if err != nil {
			return nil, err
		}
		for _, e := range page {
			if (e.Event != "labeled" && e.Event != "unlabeled") || e.Label.Name != label {
				continue
			}
			out = append(out, LabelEvent{
				ID: e.ID, Added: e.Event == "labeled", Actor: e.Actor.Login, ActorType: e.Actor.Type,
				ViaApp: e.ViaApp != nil, At: e.CreatedAt,
			})
		}
		target = next
	}
	return out, nil
}
