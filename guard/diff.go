package guard

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path"
	"strings"
)

// FileChange는 root 아래에서 바뀐 파일 하나다.
type FileChange struct {
	Path          string
	Before, After []byte // 없는 쪽은 nil
}

func git(ctx context.Context, repoDir string, args ...string) ([]byte, error) {
	var stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", repoDir}, args...)...)
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("git %s: %w: %q", args[0], err, strings.TrimSpace(stderr.String()))
	}
	return out, nil
}

// ChangedFiles는 base와 head의 merge-base에서 head까지 root 아래의 변경을 읽는다.
// git 객체만 읽고 head를 checkout하지 않는다.
func ChangedFiles(ctx context.Context, repoDir, base, head, root string) ([]FileChange, error) {
	root = path.Clean(root)
	if path.IsAbs(root) || root == "." || root == ".." || strings.HasPrefix(root, "../") {
		return nil, fmt.Errorf("root %q는 저장소 안의 하위 경로여야 함", root)
	}
	out, err := git(ctx, repoDir, "merge-base", "--end-of-options", base, head)
	if err != nil {
		return nil, err
	}
	from := strings.TrimSpace(string(out))
	// --no-renames가 없으면 root 밖으로 옮긴 파일이 삭제로 나오지 않는다.
	out, err = git(ctx, repoDir, "diff", "--no-renames", "--name-status", "-z", "--end-of-options", from, head, "--")
	if err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return nil, nil
	}
	fields := strings.Split(strings.TrimSuffix(string(out), "\x00"), "\x00")
	if len(fields)%2 != 0 {
		return nil, errors.New("git diff 출력을 해석하지 못함")
	}
	var changes []FileChange
	for i := 0; i < len(fields); i += 2 {
		status, name := fields[i], fields[i+1]
		// root 자체가 파일이나 심볼릭 링크로 바뀌는 경우도 잡는다.
		if name != root && !strings.HasPrefix(name, root+"/") {
			continue
		}
		c := FileChange{Path: name}
		if status != "A" {
			if c.Before, err = git(ctx, repoDir, "show", "--end-of-options", from+":"+name); err != nil {
				return nil, err
			}
		}
		if status != "D" {
			if c.After, err = git(ctx, repoDir, "show", "--end-of-options", head+":"+name); err != nil {
				return nil, err
			}
		}
		changes = append(changes, c)
	}
	return changes, nil
}
