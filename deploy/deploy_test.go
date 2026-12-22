package deploy

import (
	"bytes"
	"strings"
	"testing"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/yaml"
)

func documents(data []byte) [][]byte { return bytes.Split(data, []byte("\n---\n")) }

// rbacObjects는 RBAC의 문서를 kind별 client-go 타입으로 엄격하게 읽는다.
func rbacObjects(t *testing.T) map[string][]any {
	t.Helper()
	objects := map[string][]any{}
	for _, doc := range documents(RBAC) {
		var meta metav1.TypeMeta
		if err := yaml.Unmarshal(doc, &meta); err != nil {
			t.Fatal(err)
		}
		into := map[string]any{
			"v1/Namespace":                             &corev1.Namespace{},
			"v1/ServiceAccount":                        &corev1.ServiceAccount{},
			"v1/ResourceQuota":                         &corev1.ResourceQuota{},
			"rbac.authorization.k8s.io/v1/Role":        &rbacv1.Role{},
			"rbac.authorization.k8s.io/v1/RoleBinding": &rbacv1.RoleBinding{},
		}[meta.APIVersion+"/"+meta.Kind]
		if into == nil {
			t.Fatalf("허용하지 않는 객체: %s/%s", meta.APIVersion, meta.Kind)
		}
		if err := Decode(doc, into); err != nil {
			t.Fatalf("%s: %v", meta.Kind, err)
		}
		objects[meta.Kind] = append(objects[meta.Kind], into)
	}
	return objects
}

func TestManifestsDecodeStrictly(t *testing.T) {
	t.Run("originals", func(t *testing.T) {
		var job batchv1.Job
		if err := Decode(JobTemplate, &job); err != nil {
			t.Fatal(err)
		}
		rbacObjects(t)
	})
	t.Run("unknown_field", func(t *testing.T) {
		typo := strings.Replace(string(JobTemplate), "backoffLimit:", "backofLimit:", 1)
		var job batchv1.Job
		if err := Decode([]byte(typo), &job); err == nil {
			t.Fatal("모르는 필드가 통과함")
		}
	})
}

func TestRBACExactRules(t *testing.T) {
	objects := rbacObjects(t)
	for kind, n := range map[string]int{"Namespace": 1, "ServiceAccount": 2, "Role": 1, "RoleBinding": 1, "ResourceQuota": 1} {
		if len(objects[kind]) != n {
			t.Fatalf("%s = %d개, want %d", kind, len(objects[kind]), n)
		}
	}
	role := objects["Role"][0].(*rbacv1.Role)
	want := []rbacv1.PolicyRule{
		{APIGroups: []string{"batch"}, Resources: []string{"jobs"}, Verbs: []string{"create", "get", "delete"}},
		{APIGroups: []string{""}, Resources: []string{"pods"}, Verbs: []string{"list"}},
		{APIGroups: []string{""}, Resources: []string{"pods/log"}, Verbs: []string{"get"}},
	}
	if role.Namespace != "deploy-check" || !equality.Semantic.DeepEqual(role.Rules, want) {
		t.Errorf("role = %s %+v", role.Namespace, role.Rules)
	}
	binding := objects["RoleBinding"][0].(*rbacv1.RoleBinding)
	wantRef := rbacv1.RoleRef{APIGroup: "rbac.authorization.k8s.io", Kind: "Role", Name: "deploycheck-runner"}
	wantSubjects := []rbacv1.Subject{{Kind: "ServiceAccount", Name: "deploycheck-runner", Namespace: "deploy-check"}}
	if binding.Namespace != "deploy-check" || binding.RoleRef != wantRef || !equality.Semantic.DeepEqual(binding.Subjects, wantSubjects) {
		t.Errorf("binding = %+v", binding)
	}
	ns := objects["Namespace"][0].(*corev1.Namespace)
	if ns.Name != "deploy-check" || ns.Labels["pod-security.kubernetes.io/enforce"] != "restricted" {
		t.Errorf("namespace = %+v", ns.ObjectMeta)
	}
}
