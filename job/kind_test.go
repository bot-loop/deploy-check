//go:build kind

// deploy/kind/README.md로 만든 클러스터에서 실행한다. 환경 변수가 없으면 건너뛰지 않고 실패한다.
package job

import (
	"context"
	"os"
	"testing"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"

	"github.com/bot-loop/deploy-check/run"
	"github.com/bot-loop/deploy-check/runid"
)

func env(t *testing.T, name string) string {
	t.Helper()
	v := os.Getenv(name)
	if v == "" {
		t.Fatalf("%s가 필요함", name)
	}
	return v
}

func kindClient(t *testing.T) kubernetes.Interface {
	t.Helper()
	client, err := Connect("", env(t, "DEPLOYCHECK_KIND_CONTEXT"))
	if err != nil {
		t.Fatal(err)
	}
	return client
}

func kindRun(t *testing.T, client kubernetes.Interface, version string, wait time.Duration) (Config, run.Result) {
	t.Helper()
	id, err := runid.New()
	if err != nil {
		t.Fatal(err)
	}
	c := config()
	c.RunID, c.Image = id, env(t, "DEPLOYCHECK_KIND_IMAGE")
	c.TargetVersion, c.Probe.Want, c.Probe.Wait = version, version, wait
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	res, err := Runner{Client: client}.Run(ctx, c)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("job %s: verdict=%s reason=%s version_checked=%v detail=%q", name(id), res.Verdict, res.Reason, res.VersionChecked, res.Detail)
	for _, f := range res.Files {
		t.Logf("  %s: %s (requests %d, asserts %d)", f.Name, f.Verdict, f.Requests, f.Asserts)
	}
	return c, res
}

// wantGone은 Job과 Pod이 지워졌는지 본다. 백그라운드 삭제라 잠시 기다린다.
func wantGone(t *testing.T, client kubernetes.Interface, c Config) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	for {
		_, err := client.BatchV1().Jobs(c.Namespace).Get(ctx, name(c.RunID), metav1.GetOptions{})
		pods, listErr := client.CoreV1().Pods(c.Namespace).List(ctx,
			metav1.ListOptions{LabelSelector: batchv1.JobNameLabel + "=" + name(c.RunID)})
		if listErr != nil {
			t.Fatal(listErr)
		}
		if apierrors.IsNotFound(err) && len(pods.Items) == 0 {
			return
		}
		select {
		case <-ctx.Done():
			t.Fatalf("Job이나 Pod이 남음: job err = %v, pods = %d", err, len(pods.Items))
		case <-time.After(time.Second):
		}
	}
}

func TestKindJobPass(t *testing.T) {
	client := kindClient(t)
	c, res := kindRun(t, client, "v2", time.Minute)
	wantVerdict(t, res, run.Pass, "")
	if !res.VersionChecked || res.CleanupError != "" || len(res.Files) == 0 {
		t.Errorf("result = %+v", res)
	}
	wantGone(t, client, c)
}

func TestKindJobVersionMismatch(t *testing.T) {
	client := kindClient(t)
	c, res := kindRun(t, client, "v3", 10*time.Second)
	wantVerdict(t, res, run.Undecidable, run.VersionMismatch)
	if res.VersionChecked || len(res.Files) != 0 {
		t.Errorf("result = %+v", res)
	}
	wantGone(t, client, c)
}

func TestKindOtherNamespaceDenied(t *testing.T) {
	client := kindClient(t)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	j := existing(t, func(j *batchv1.Job) { j.Namespace = "demo" })
	_, create := client.BatchV1().Jobs("demo").Create(ctx, j, metav1.CreateOptions{DryRun: []string{metav1.DryRunAll}})
	_, list := client.CoreV1().Pods("demo").List(ctx, metav1.ListOptions{})
	_, secrets := client.CoreV1().Secrets("deploy-check").List(ctx, metav1.ListOptions{})
	_, secret := client.CoreV1().Secrets("deploy-check").Get(ctx, "any", metav1.GetOptions{})
	for name, err := range map[string]error{"job create": create, "pod list": list, "secret list": secrets, "secret get": secret} {
		t.Logf("%s: %v", name, err)
		if !apierrors.IsForbidden(err) {
			t.Errorf("%s: err = %v, want Forbidden", name, err)
		}
	}
}
