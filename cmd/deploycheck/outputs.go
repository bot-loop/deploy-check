package main

import (
	"errors"
	"flag"
	"os"
	"path/filepath"
	"strings"

	"github.com/bot-loop/deploy-check/run"
	"github.com/bot-loop/deploy-check/targets"
)

// flagValue는 args에서 name 플래그의 마지막 값을 읽는다. 없으면 기본값이다.
// fs.Parse는 첫 오류에서 멈추므로 인자 오류에서도 지울 곳을 알려면 뒤까지 따로 읽어야 한다.
func flagValue(fs *flag.FlagSet, args []string, name string) string {
	value := fs.Lookup(name).DefValue
	for i := 0; i < len(args) && args[i] != "--"; i++ {
		rest, ok := strings.CutPrefix(args[i], "-")
		if !ok {
			continue
		}
		key, v, inline := strings.Cut(strings.TrimPrefix(rest, "-"), "=")
		f := fs.Lookup(key)
		if f == nil {
			continue
		}
		if !inline {
			if b, ok := f.Value.(interface{ IsBoolFlag() bool }); ok && b.IsBoolFlag() {
				continue
			}
			if i++; i == len(args) {
				break
			}
			v = args[i]
		}
		if key == name {
			value = v
		}
	}
	return value
}

// removeOutputs는 dir에 남은 이전 출력 파일을 지운다. 하나를 지우지 못해도 나머지를 지운다.
func removeOutputs(dir string, names ...string) error {
	var errs []error
	for _, name := range names {
		errs = append(errs, run.RemoveFile(dir, name))
	}
	return errors.Join(errs...)
}

// removeRunOutputs는 result.json과 그것에서 만든 이전 출력을 지운다. result.json을 새로 쓰는 명령이 부른다.
// compare.json은 result.json 없이도 만들어 이번 확인보다 먼저 있을 수 있어 둔다.
func removeRunOutputs(dir string) error {
	return errors.Join(run.RemoveResult(dir), removeOutputs(dir, suspectsFile, notesFile, markdownFile, reportFile))
}

// serviceDirs는 handle이 결과를 남기는 <out>/<service> 목록이다.
// 규칙 파일을 읽지 못하면 서비스 이름을 몰라, spans.jsonl이 있는 하위 디렉터리를 고른다.
func serviceDirs(out string, rules targets.Rules, rulesErr error) ([]string, error) {
	var dirs []string
	if rulesErr == nil {
		for _, repo := range rules.Repositories {
			for _, s := range repo.Services {
				dirs = append(dirs, filepath.Join(out, s.Service))
			}
		}
		return dirs, nil
	}
	entries, err := os.ReadDir(out)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		dir := filepath.Join(out, e.Name())
		if _, err := os.Stat(filepath.Join(dir, "spans.jsonl")); err == nil {
			dirs = append(dirs, dir)
		}
	}
	return dirs, nil
}
