package deployverify

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/bot-loop/deploy-check/ghapi"
)

// maxFile은 설정 파일 하나의 상한이다.
const maxFile = 1 << 20

// GitHubFiles는 contents API로 파일을 읽는 FileReader다.
type GitHubFiles struct {
	Client *ghapi.Client
	APIURL string // Client를 만든 주소
}

var _ FileReader = GitHubFiles{}

// ReadFile은 repo의 커밋 sha에 있는 path를 읽는다.
func (g GitHubFiles) ReadFile(ctx context.Context, repo, path, sha string) ([]byte, error) {
	segments := strings.Split(path, "/")
	for i, s := range segments {
		segments[i] = url.PathEscape(s)
	}
	data, err := g.Client.Raw(ctx, "/repos/"+repo+"/contents/"+strings.Join(segments, "/"), url.Values{"ref": {sha}})
	if errors.Is(err, ghapi.ErrNotFound) {
		// 토큰이 저장소를 못 읽어도 404다. 커밋을 읽을 수 있을 때만 파일이 없는 것으로 본다.
		var commit struct{}
		target := strings.TrimSuffix(g.APIURL, "/") + "/repos/" + repo + "/git/commits/" + sha
		if _, cerr := g.Client.JSON(ctx, target, &commit); cerr != nil {
			// ErrNotFound로 읽히지 않게 %v로 적는다.
			return nil, fmt.Errorf("파일이 없는지 확인하지 못함: %v", cerr)
		}
	}
	if err != nil {
		return nil, err
	}
	if len(data) > maxFile {
		return nil, fmt.Errorf("파일이 %d바이트를 넘음", maxFile)
	}
	return data, nil
}
