package targets

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func testRules(t *testing.T) Rules {
	t.Helper()
	r, err := Load("testdata/rules.yaml")
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestLoadRules(t *testing.T) {
	r := testRules(t)
	s := r.Repositories[0].Services[0]
	if s.Repository != "example/deploy-config" || s.Target != "http://demo.demo.svc:8080" {
		t.Errorf("service = %+v", s)
	}
	if _, err := Load("../deploy/targets.example.yaml"); err != nil {
		t.Errorf("example: %v", err)
	}

	data, err := os.ReadFile("testdata/rules.yaml")
	if err != nil {
		t.Fatal(err)
	}
	// 앞의 것을 뒤의 것으로 한 번 바꾼 규칙은 거부해야 한다.
	for name, edit := range map[string][2]string{
		"no_probe":          {"        probe: {path: /healthz, header: X-Demo-Version}\n", ""},
		"no_probe_header":   {"header: X-Demo-Version", "header: ''"},
		"unknown_field":     {"branch: main", "branch: main\n    mode: fast"},
		"schema_version":    {"schema_version: 1", "schema_version: 2"},
		"repository_name":   {"name: example/deploy-config", "name: example/deploy-config/../x"},
		"no_branch":         {"branch: main", "branch: ''"},
		"service_name":      {"service: demo", "service: ../demo"},
		"duplicate_service": {"service: orders", "service: demo"},
		"parent_file":       {"file: apps/demo/kustomization.yaml", "file: ../kustomization.yaml"},
		"inner_parent_file": {"file: apps/demo/kustomization.yaml", "file: apps/../kustomization.yaml"},
		"absolute_file":     {"file: apps/demo/kustomization.yaml", "file: /etc/passwd"},
		"target_path":       {"target: http://orders.orders.svc:8080", "target: http://orders.orders.svc:8080/x"},
		"two_extractors":    {"{kustomize_image: ghcr.io/example/demo}", "{kustomize_image: a, pointer: /a}"},
		"no_extractor":      {"{kustomize_image: ghcr.io/example/demo}", "{}"},
		"digest_only_rule":  {"{kustomize_image: ghcr.io/example/demo}", "{kustomize_image: a, digest_pointer: /d}"},
		"relative_pointer":  {"pointer: /image/tag", "pointer: image/tag"},
		"source_repository": {"    services:\n      - service: demo\n", "    services:\n      - service: demo\n        source_repository: nope\n"},
		"second_document":   {"header: X-App-Version}\n", "header: X-App-Version}\n---\nschema_version: 1\n"},
	} {
		t.Run(name, func(t *testing.T) {
			if !strings.Contains(string(data), edit[0]) {
				t.Fatalf("바꿀 곳이 없음: %q", edit[0])
			}
			path := filepath.Join(t.TempDir(), "rules.yaml")
			if err := os.WriteFile(path, []byte(strings.Replace(string(data), edit[0], edit[1], 1)), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := Load(path); err == nil {
				t.Error("err = nil")
			}
		})
	}
}
