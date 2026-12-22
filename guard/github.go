package guard

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/bot-loop/deploy-check/ghapi"
)

const maxResponse = ghapi.MaxResponse

// Client는 저장소 하나를 읽는 GitHub REST API 클라이언트다. 재시도하지 않는다.
type Client struct {
	api  *ghapi.Client
	base string
	repo string
}

var _ API = (*Client)(nil)

// NewClient는 apiURL의 repo("소유자/저장소")를 읽는 클라이언트를 만든다.
func NewClient(apiURL, repo, token string) (*Client, error) {
	api, err := ghapi.New(apiURL, token)
	if err != nil {
		return nil, err
	}
	return &Client{api: api, base: strings.TrimSuffix(apiURL, "/"), repo: repo}, nil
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
	target := c.base + "/repos/" + c.repo + "/pulls/" + strconv.Itoa(number)
	if _, err := c.api.JSON(ctx, target, &body); err != nil {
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
	if _, err := c.api.JSON(ctx, c.base+"/repos/"+repo+"/activity?"+query.Encode(), &body); err != nil {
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
	target := c.base + "/repos/" + c.repo + "/issues/" + strconv.Itoa(number) + "/events?per_page=100"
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
		next, err := c.api.JSON(ctx, target, &page)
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
