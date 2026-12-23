package deployverify

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/bot-loop/deploy-check/ghapi"
	"github.com/bot-loop/deploy-check/job"
	"github.com/bot-loop/deploy-check/run"
	"github.com/bot-loop/deploy-check/runid"
	"github.com/bot-loop/deploy-check/suspects"
	"github.com/bot-loop/deploy-check/targets"
)

// job 명령의 기본값과 같다.
const (
	versionWait = 5 * time.Minute
	runTimeout  = 2 * time.Minute
)

// EventLoader는 task.v1의 event_ref가 가리키는 push 이벤트 본문을 읽는다.
type EventLoader interface {
	Load(ctx context.Context, ref string) ([]byte, error)
}

// FileReader는 커밋 sha의 파일을 읽는다. 커밋은 읽히는데 파일이 없을 때만 ghapi.ErrNotFound다.
type FileReader interface {
	ReadFile(ctx context.Context, repo, path, sha string) ([]byte, error)
}

// JobRunner는 job.Runner다.
type JobRunner interface {
	Run(ctx context.Context, c job.Config) (run.Result, error)
}

// Handler는 task.v1 하나를 처리한다.
type Handler struct {
	Rules     targets.Rules
	Events    EventLoader
	Files     FileReader
	Jobs      JobRunner
	Image     string
	Namespace string
	// GitHub는 source_repository가 있는 서비스가 실패하면 관련 PR을 읽는다. nil이면 계산하지 않는다.
	GitHub  *ghapi.Client
	History suspects.History
}

// Outcome은 작업 하나에서 무시한 것과 실행한 결과다. 순서는 규칙 파일 순서다.
type Outcome struct {
	Ignored  []targets.Ignored
	Results  []run.Result
	Suspects []Suspects
}

// Suspects는 실패한 서비스 하나의 관련 PR 계산이다. Err는 계산하지 못한 이유이고 확인의 판정을 바꾸지 않는다.
type Suspects struct {
	suspects.Report
	Err error
}

type planned struct {
	config  job.Config
	digest  string
	service targets.Service
}

// Handle은 버전이 바뀐 서비스마다 확인 Job을 하나씩 실행한다.
// 모든 서비스의 버전을 읽은 뒤에 실행하므로 읽기나 추출에 실패하면 Job을 만들지 않는다.
func (h Handler) Handle(ctx context.Context, t Task) (out Outcome, _ error) {
	if err := h.check(t); err != nil {
		return out, err
	}
	// 이벤트와 파일 읽기, Job 실행, 관련 PR 계산이 작업의 deadline 하나를 같이 쓴다.
	ctx, cancel := context.WithDeadline(ctx, t.Deadline)
	defer cancel()
	data, err := h.Events.Load(ctx, t.EventRef)
	if err != nil {
		return out, fmt.Errorf("이벤트 읽기: %w", err)
	}
	event, err := targets.ParsePushEvent(data)
	if err != nil {
		return out, err
	}
	services, ignored := h.Rules.Plan(event)
	if ignored.Reason != "" {
		out.Ignored = append(out.Ignored, ignored)
		return out, nil
	}
	var plan []planned
	for _, s := range services {
		version, reason, err := h.changed(ctx, s, event)
		if err != nil {
			return out, fmt.Errorf("서비스 %s: %w", s.Service, err)
		}
		if reason != "" {
			out.Ignored = append(out.Ignored, targets.Ignored{Service: s.Service, Reason: reason})
			continue
		}
		plan = append(plan, planned{config: h.config(t, s, version.Target()), digest: version.Digest, service: s})
	}

	// 관련 PR 계산이 뒤 서비스의 deadline을 쓰지 않게 Job을 모두 실행한 뒤에 한다.
	defer func() { out.Suspects = h.suspects(ctx, plan, out.Results) }()
	for _, p := range plan {
		var res run.Result
		if ctx.Err() != nil {
			res = notStarted(p.config)
		} else if res, err = h.Jobs.Run(ctx, p.config); err != nil {
			return out, fmt.Errorf("서비스 %s: %w", p.config.Service, err)
		}
		res.ImageDigest, res.ConfigSHA = p.digest, event.After
		out.Results = append(out.Results, res)
	}
	return out, nil
}

// suspects는 실패한 서비스의 관련 PR을 계산한다. results[i]는 plan[i]의 결과다.
func (h Handler) suspects(ctx context.Context, plan []planned, results []run.Result) (out []Suspects) {
	for i, res := range results {
		s := plan[i].service
		if h.GitHub == nil || res.Verdict != run.Fail || s.SourceRepository == "" {
			continue
		}
		var failed []string
		for _, f := range res.Files {
			if f.Verdict == run.Fail {
				failed = append(failed, f.Name)
			}
		}
		report, err := suspects.Find(ctx, h.GitHub, suspects.Query{
			Service: s.Service, TargetVersion: res.TargetVersion, Repository: s.SourceRepository,
			History: h.History, Failed: failed, Paths: s.SuspectPaths,
		})
		out = append(out, Suspects{Report: report, Err: err})
	}
	return out
}

// check는 이벤트를 읽기 전에 모든 서비스의 Job이 만들어지는지 본다. 버전은 아직 몰라 자리만 채운다.
func (h Handler) check(t Task) error {
	for _, repo := range h.Rules.Repositories {
		for _, s := range repo.Services {
			if _, err := job.Manifest(h.config(t, s, "v0")); err != nil {
				return fmt.Errorf("서비스 %s: %w", s.Service, err)
			}
		}
	}
	return nil
}

// changed는 before와 after의 버전을 비교한다. 실행하지 않을 때는 이유를 돌려준다.
func (h Handler) changed(ctx context.Context, s targets.Service, e targets.PushEvent) (targets.Version, string, error) {
	// 저장소와 파일 경로는 이벤트 본문이 아니라 규칙 파일의 값이다.
	read := func(sha string) (targets.Version, error) {
		data, err := h.Files.ReadFile(ctx, s.Repository, s.File, sha)
		if err != nil {
			return targets.Version{}, fmt.Errorf("%s@%s: %w", s.File, sha, err)
		}
		v, err := s.Version(data)
		if err != nil {
			return targets.Version{}, fmt.Errorf("%s@%s: %w", s.File, sha, err)
		}
		return v, nil
	}
	after, err := read(e.After)
	if errors.Is(err, ghapi.ErrNotFound) {
		return after, targets.Removed, nil
	}
	if err != nil {
		return after, "", err
	}
	before, err := read(e.Before)
	// before에 파일이 없으면 새 서비스다.
	if errors.Is(err, ghapi.ErrNotFound) {
		return after, "", nil
	}
	if err != nil {
		return after, "", err
	}
	if before == after {
		return after, targets.VersionUnchanged, nil
	}
	return after, "", nil
}

func (h Handler) config(t Task, s targets.Service, version string) job.Config {
	return job.Config{
		// 같은 작업을 재시도하면 같은 Job을 이어서 기다린다.
		RunID:   runid.Derive(t.ID, s.Service, version),
		Service: s.Service, Target: s.Target, TargetVersion: version,
		Image: h.Image, Namespace: h.Namespace,
		BotVersion: t.BotVersion, Trigger: t.Trigger, DataScope: t.DataScope,
		Probe:   run.Probe{Path: s.Probe.Path, Header: s.Probe.Header, Want: version, Wait: versionWait},
		Timeout: runTimeout,
	}
}

// notStarted는 작업의 deadline이 지나 시작하지 못한 서비스의 결과다.
func notStarted(c job.Config) run.Result {
	now := time.Now().UTC()
	return run.Result{
		SchemaVersion: 1, RunID: c.RunID, Service: c.Service, Target: c.Target, TargetVersion: c.TargetVersion,
		StartedAt: now, FinishedAt: now, Verdict: run.Undecidable, Reason: run.Cancelled,
		Detail: "deadline이 지나 시작하지 못함", Files: []run.FileResult{},
	}
}
