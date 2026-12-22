// Package job은 확인을 일회용 Kubernetes Job으로 실행하고 결과를 모은다.
package job

import (
	"fmt"
	"math"
	"regexp"
	"strings"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	"k8s.io/apimachinery/pkg/util/validation"

	"github.com/bot-loop/deploy-check/deploy"
	"github.com/bot-loop/deploy-check/run"
	"github.com/bot-loop/deploy-check/runid"
)

// Config는 확인 Job 하나의 입력이다.
type Config struct {
	RunID                          runid.ID
	Service, Target, TargetVersion string
	Image, Namespace               string
	BotVersion, Trigger, DataScope string
	Probe                          run.Probe
	Timeout                        time.Duration // Hurl 실행의 상한. Probe.Wait는 따로 센다
}

const (
	container = "deploycheck"
	// deadlineSlack은 Pod 시작과 Hurl 실행 앞뒤에 드는 시간이다.
	deadlineSlack = 60 * time.Second

	annotationService = "deploy-check/service"
	annotationVersion = "deploy-check/version"
	annotationTarget  = "deploy-check/target"
	annotationImage   = "deploy-check/image"
)

var (
	// 기대값 디렉터리 이름 규칙과 같다. 컨테이너 안의 경로가 되므로 구분자를 받지 않는다.
	servicePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)
	tagPattern     = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$`)
	digestPattern  = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
)

// checkImage는 어떤 이미지인지 적지 않은 참조를 거부한다. 다이제스트가 있으면 태그는 보지 않는다.
func checkImage(image string) error {
	bad := fmt.Errorf("%w: image에는 latest가 아닌 태그나 sha256 다이제스트가 있어야 함", run.ErrInput)
	if image == "" || strings.ContainsAny(image, " \t\r\n") {
		return bad
	}
	if name, digest, ok := strings.Cut(image, "@"); ok {
		if name == "" || !digestPattern.MatchString(digest) {
			return bad
		}
		return nil
	}
	// 마지막 "/" 뒤의 ":"만 태그다. 앞의 것은 레지스트리 포트다.
	name, tag, _ := strings.Cut(image[strings.LastIndex(image, "/")+1:], ":")
	// 태그가 없으면 tag가 빈 값이라 tagPattern에 맞지 않는다.
	if name == "" || tag == "latest" || !tagPattern.MatchString(tag) {
		return bad
	}
	return nil
}

// check는 c를 검사하고 대상 주소를 결과에 남는 모양으로 바꾼다.
func (c *Config) check() error {
	input := func(format string, args ...any) error {
		return fmt.Errorf("%w: "+format, append([]any{run.ErrInput}, args...)...)
	}
	if _, err := runid.Parse(string(c.RunID)); err != nil {
		return input("%w", err)
	}
	if !servicePattern.MatchString(c.Service) {
		return input("service는 %s 형식이어야 함", servicePattern)
	}
	if errs := validation.IsDNS1123Label(c.Namespace); len(errs) > 0 {
		return input("namespace: %s", strings.Join(errs, ", "))
	}
	if c.TargetVersion == "" || c.BotVersion == "" || c.Trigger == "" || c.DataScope == "" {
		return input("version, bot-version, trigger, data-scope가 필요함")
	}
	if c.Timeout <= 0 {
		return input("timeout은 0보다 커야 함")
	}
	if c.Probe.Want != c.TargetVersion {
		return input("확인할 버전이 대상 버전과 다름")
	}
	if err := c.Probe.Check(); err != nil {
		return err
	}
	target, err := run.ParseTarget(c.Target)
	if err != nil {
		return err
	}
	c.Target = target
	return checkImage(c.Image)
}

func name(id runid.ID) string { return "dc-" + string(id) }

// Manifest는 deploy.JobTemplate에 값을 넣은 Job을 만든다. 입력이 틀리면 run.ErrInput으로 감싼 오류다.
func Manifest(c Config) (*batchv1.Job, error) {
	if err := c.check(); err != nil {
		return nil, err
	}
	var j batchv1.Job
	if err := deploy.Decode(deploy.JobTemplate, &j); err != nil {
		return nil, fmt.Errorf("%w: job template: %w", run.ErrInput, err)
	}
	// 값은 Go 필드에만 넣는다. 문자열 치환을 하지 않아 입력이 YAML 구조를 바꾸지 못한다.
	j.Name, j.Namespace = name(c.RunID), c.Namespace
	j.Annotations = map[string]string{
		annotationService: c.Service,
		annotationVersion: c.TargetVersion,
		annotationTarget:  c.Target,
		annotationImage:   c.Image,
	}
	deadline := int64(math.Ceil((c.Probe.Wait + c.Timeout + deadlineSlack).Seconds()))
	j.Spec.ActiveDeadlineSeconds = &deadline
	main := &j.Spec.Template.Spec.Containers[0]
	main.Image = c.Image
	main.Args = []string{
		"run",
		"--suite", "/expect/" + c.Service,
		"--out", "/work/out",
		"--result-line",
		"--run-id", string(c.RunID),
		"--target", c.Target,
		"--target-version", c.TargetVersion,
		"--bot-version", c.BotVersion,
		"--trigger", c.Trigger,
		"--data-scope", c.DataScope,
		"--timeout", c.Timeout.String(),
		"--version-path", c.Probe.Path,
		"--version-header", c.Probe.Header,
		"--version-wait", c.Probe.Wait.String(),
	}
	// 컨테이너는 $(이름)을 환경 변수로 바꾼다. "$$"로 적어 값 그대로 넘긴다.
	for i, a := range main.Args {
		main.Args[i] = strings.ReplaceAll(a, "$", "$$")
	}
	return &j, nil
}
