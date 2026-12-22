package targets

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/bot-loop/deploy-check/run"
)

// maxCommits는 push 이벤트의 commits에 실리는 상한이다. 이 수면 목록이 잘렸을 수 있다.
const maxCommits = 2048

var shaPattern = regexp.MustCompile(`^([0-9a-f]{40}|[0-9a-f]{64})$`)

// PushEvent는 push 이벤트 본문에서 쓰는 필드다. 본문의 URL과 문구는 읽지 않는다.
type PushEvent struct {
	Repository               string
	Ref, Before, After       string
	Created, Deleted, Forced bool
	Commits                  int
	Changed                  []string // 커밋들이 더하고 고치고 지운 파일
}

// ParsePushEvent는 push 이벤트 본문을 읽는다. 필드가 빠졌거나 커밋 id가 틀리면 run.ErrInput이다.
func ParsePushEvent(data []byte) (PushEvent, error) {
	var body struct {
		Repository *struct {
			FullName string `json:"full_name"`
		} `json:"repository"`
		Ref     string `json:"ref"`
		Before  string `json:"before"`
		After   string `json:"after"`
		Created *bool  `json:"created"`
		Deleted *bool  `json:"deleted"`
		Forced  *bool  `json:"forced"`
		Commits *[]struct {
			Added    []string `json:"added"`
			Modified []string `json:"modified"`
			Removed  []string `json:"removed"`
		} `json:"commits"`
	}
	if err := json.Unmarshal(data, &body); err != nil {
		return PushEvent{}, fmt.Errorf("%w: push 이벤트: %w", run.ErrInput, err)
	}
	if body.Repository == nil || body.Repository.FullName == "" || body.Ref == "" ||
		body.Created == nil || body.Deleted == nil || body.Forced == nil || body.Commits == nil {
		return PushEvent{}, fmt.Errorf("%w: push 이벤트에 필요한 필드가 없음", run.ErrInput)
	}
	// 커밋 id는 API 요청의 ref가 된다.
	if !shaPattern.MatchString(body.Before) || !shaPattern.MatchString(body.After) {
		return PushEvent{}, fmt.Errorf("%w: push 이벤트의 before와 after는 40자나 64자 16진이어야 함", run.ErrInput)
	}
	e := PushEvent{
		Repository: body.Repository.FullName, Ref: body.Ref, Before: body.Before, After: body.After,
		Created: *body.Created, Deleted: *body.Deleted, Forced: *body.Forced, Commits: len(*body.Commits),
	}
	for _, c := range *body.Commits {
		e.Changed = slices.Concat(e.Changed, c.Added, c.Modified, c.Removed)
	}
	return e, nil
}

// 확인하지 않는 이유.
const (
	RepositoryNotAllowed = "repository_not_allowed"
	OtherBranch          = "other_branch"
	BranchEvent          = "branch_event"
	NoMatchingFile       = "no_matching_file"
	Removed              = "removed"
	VersionUnchanged     = "version_unchanged"
)

// Ignored는 확인하지 않는 것과 그 이유다. Service가 비어 있으면 이벤트 전체다.
type Ignored struct {
	Service string `json:"service,omitempty"`
	Reason  string `json:"reason"`
}

// Plan은 e에서 버전을 비교할 서비스를 규칙 파일 순서로 돌려준다.
// 이벤트 전체를 무시하면 서비스 없이 Ignored.Reason을 채운다.
func (r Rules) Plan(e PushEvent) ([]Service, Ignored) {
	i := slices.IndexFunc(r.Repositories, func(repo Repository) bool {
		return strings.EqualFold(repo.Name, e.Repository)
	})
	if i < 0 {
		return nil, Ignored{Reason: RepositoryNotAllowed}
	}
	repo := r.Repositories[i]
	if e.Ref != "refs/heads/"+repo.Branch {
		return nil, Ignored{Reason: OtherBranch}
	}
	if e.Created || e.Deleted {
		return nil, Ignored{Reason: BranchEvent}
	}
	// 강제 push와 잘린 목록은 바뀐 파일을 다 알 수 없어 모든 파일을 비교한다.
	if e.Forced || e.Commits >= maxCommits {
		return repo.Services, Ignored{}
	}
	var out []Service
	for _, s := range repo.Services {
		if slices.Contains(e.Changed, s.File) {
			out = append(out, s)
		}
	}
	if len(out) == 0 {
		return nil, Ignored{Reason: NoMatchingFile}
	}
	return out, Ignored{}
}
