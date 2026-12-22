package job

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"

	"github.com/bot-loop/deploy-check/run"
)

const testID = "0123456789abcdef"

func config() Config {
	return Config{
		RunID:   testID,
		Service: "demo", Target: "http://demo.demo.svc:8080", TargetVersion: "v2",
		Image: "deploy-check:ci", Namespace: "deploy-check",
		BotVersion: "0.2.0", Trigger: "human", DataScope: "internal",
		Probe:   run.Probe{Path: "/healthz", Header: "X-Demo-Version", Want: "v2", Wait: 5 * time.Minute},
		Timeout: 2 * time.Minute,
	}
}

func TestManifest(t *testing.T) {
	c := config()
	c.Target += "/"
	j, err := Manifest(c)
	if err != nil {
		t.Fatal(err)
	}
	if j.Name != "dc-"+testID || j.Namespace != "deploy-check" {
		t.Errorf("name = %s/%s", j.Namespace, j.Name)
	}
	want := map[string]string{
		"deploy-check/service": "demo", "deploy-check/version": "v2",
		"deploy-check/target": "http://demo.demo.svc:8080", "deploy-check/image": "deploy-check:ci",
	}
	for k, v := range want {
		if j.Annotations[k] != v {
			t.Errorf("%s = %q, want %q", k, j.Annotations[k], v)
		}
	}
	main := j.Spec.Template.Spec.Containers[0]
	wantArgs := []string{
		"run", "--suite", "/expect/demo", "--out", "/work/out", "--result-line", "--run-id", testID,
		"--target", "http://demo.demo.svc:8080", "--target-version", "v2",
		"--bot-version", "0.2.0", "--trigger", "human", "--data-scope", "internal", "--timeout", "2m0s",
		"--version-path", "/healthz", "--version-header", "X-Demo-Version", "--version-wait", "5m0s",
	}
	if main.Image != "deploy-check:ci" || !slices.Equal(main.Args, wantArgs) || len(main.Command) != 0 {
		t.Errorf("image = %s, command = %q, args = %q", main.Image, main.Command, main.Args)
	}
}

func TestManifestLimits(t *testing.T) {
	c := config()
	c.Probe.Wait, c.Timeout = 90*time.Second+time.Millisecond, time.Minute
	j, err := Manifest(c)
	if err != nil {
		t.Fatal(err)
	}
	s := j.Spec
	t.Run("backoff", func(t *testing.T) {
		if s.BackoffLimit == nil || *s.BackoffLimit != 0 || s.Template.Spec.RestartPolicy != corev1.RestartPolicyNever {
			t.Errorf("backoffLimit = %v, restartPolicy = %s", s.BackoffLimit, s.Template.Spec.RestartPolicy)
		}
	})
	t.Run("deadline", func(t *testing.T) {
		// ceil(90.001 + 60) + 60
		if s.ActiveDeadlineSeconds == nil || *s.ActiveDeadlineSeconds != 211 {
			t.Errorf("activeDeadlineSeconds = %v", s.ActiveDeadlineSeconds)
		}
	})
	t.Run("ttl", func(t *testing.T) {
		if s.TTLSecondsAfterFinished == nil || *s.TTLSecondsAfterFinished != 600 {
			t.Errorf("ttl = %v", s.TTLSecondsAfterFinished)
		}
	})
}

func TestManifestPodSecurity(t *testing.T) {
	j, err := Manifest(config())
	if err != nil {
		t.Fatal(err)
	}
	pod := j.Spec.Template.Spec
	main := pod.Containers[0]
	sc := main.SecurityContext
	if sc == nil || pod.SecurityContext == nil {
		t.Fatal("securityContext 없음")
	}
	t.Run("token", func(t *testing.T) {
		if pod.AutomountServiceAccountToken == nil || *pod.AutomountServiceAccountToken || pod.ServiceAccountName != "deploycheck-job" {
			t.Errorf("automount = %v, account = %s", pod.AutomountServiceAccountToken, pod.ServiceAccountName)
		}
	})
	t.Run("non_root", func(t *testing.T) {
		p := pod.SecurityContext
		if p.RunAsNonRoot == nil || !*p.RunAsNonRoot || p.RunAsUser == nil || *p.RunAsUser != 65532 ||
			sc.AllowPrivilegeEscalation == nil || *sc.AllowPrivilegeEscalation ||
			p.SeccompProfile == nil || p.SeccompProfile.Type != corev1.SeccompProfileTypeRuntimeDefault {
			t.Errorf("pod = %+v, container = %+v", p, sc)
		}
	})
	t.Run("read_only_root", func(t *testing.T) {
		if sc.ReadOnlyRootFilesystem == nil || !*sc.ReadOnlyRootFilesystem {
			t.Error("루트가 쓰기 가능")
		}
		// 읽기 전용 루트에서 임시 폴더를 만들 곳
		if !slices.Contains(main.Env, corev1.EnvVar{Name: "TMPDIR", Value: "/work"}) ||
			len(main.VolumeMounts) != 1 || main.VolumeMounts[0].MountPath != "/work" {
			t.Errorf("env = %v, mounts = %v", main.Env, main.VolumeMounts)
		}
	})
	t.Run("capabilities", func(t *testing.T) {
		if sc.Capabilities == nil || !slices.Equal(sc.Capabilities.Drop, []corev1.Capability{"ALL"}) || len(sc.Capabilities.Add) != 0 {
			t.Errorf("capabilities = %+v", sc.Capabilities)
		}
	})
}

func TestManifestKeepsArgumentsLiteral(t *testing.T) {
	c := config()
	version := "v2\"\n      privileged: true # $(HOME) {{x}}"
	c.TargetVersion, c.Probe.Want = version, version
	j, err := Manifest(c)
	if err != nil {
		t.Fatal(err)
	}
	args := j.Spec.Template.Spec.Containers[0].Args
	// 컨테이너는 "$$"를 "$" 하나로 읽는다.
	got := strings.ReplaceAll(args[slices.Index(args, "--target-version")+1], "$$", "$")
	if got != version || j.Annotations["deploy-check/version"] != version {
		t.Errorf("args = %q, annotation = %q", got, j.Annotations["deploy-check/version"])
	}
	if strings.Contains(strings.ReplaceAll(strings.Join(args, " "), "$$", ""), "$") {
		t.Errorf("환경 변수로 바뀔 수 있는 인자: %q", args)
	}
	if sc := j.Spec.Template.Spec.Containers[0].SecurityContext; sc.Privileged != nil {
		t.Errorf("privileged = %v", *sc.Privileged)
	}
}

func TestManifestRejectsImage(t *testing.T) {
	digest := "@sha256:" + strings.Repeat("a", 64)
	for name, image := range map[string]string{
		"latest":       "deploy-check:latest",
		"no_tag":       "deploy-check",
		"port_no_tag":  "registry.example:5000/deploy-check",
		"empty":        "",
		"empty_tag":    "deploy-check:",
		"short_digest": "deploy-check@sha256:abc",
		"digest_only":  digest,
		"space":        "deploy-check:v1 x",
	} {
		t.Run(name, func(t *testing.T) {
			c := config()
			c.Image = image
			if _, err := Manifest(c); !errors.Is(err, run.ErrInput) {
				t.Errorf("image %q: err = %v", image, err)
			}
		})
	}
	for _, image := range []string{"registry.example:5000/deploy-check:v1", "deploy-check" + digest} {
		c := config()
		c.Image = image
		if _, err := Manifest(c); err != nil {
			t.Errorf("image %q: %v", image, err)
		}
	}
}

func TestManifestRejectsInput(t *testing.T) {
	for name, mutate := range map[string]func(*Config){
		"run_id":      func(c *Config) { c.RunID = "x" },
		"service":     func(c *Config) { c.Service = "../demo" },
		"namespace":   func(c *Config) { c.Namespace = "A/b" },
		"version":     func(c *Config) { c.TargetVersion, c.Probe.Want = "", "" },
		"bot_version": func(c *Config) { c.BotVersion = "" },
		"want":        func(c *Config) { c.Probe.Want = "v1" },
		"path":        func(c *Config) { c.Probe.Path = "healthz" },
		"header":      func(c *Config) { c.Probe.Header = "" },
		"wait":        func(c *Config) { c.Probe.Wait = 0 },
		"timeout":     func(c *Config) { c.Timeout = 0 },
		"target":      func(c *Config) { c.Target = "demo:8080" },
	} {
		t.Run(name, func(t *testing.T) {
			c := config()
			mutate(&c)
			if _, err := Manifest(c); !errors.Is(err, run.ErrInput) {
				t.Errorf("err = %v", err)
			}
		})
	}
}
