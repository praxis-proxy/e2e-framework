/*
Copyright 2026 The Kubernetes Authors.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package kustomize_test

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/praxis-proxy/e2e-framework/klient/decoder"
	"github.com/praxis-proxy/e2e-framework/third_party/kustomize"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
)

func writeFixture(t *testing.T, root, name, content string) {
	t.Helper()
	path := filepath.Join(root, name)
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestBuildOverlayWithoutExecutable(t *testing.T) {
	root := t.TempDir()
	writeFixture(t, root, "base/kustomization.yaml", "resources:\n- workload.yaml\n")
	writeFixture(t, root, "base/workload.yaml", `apiVersion: apps/v1
kind: Deployment
metadata:
  name: echo
spec:
  replicas: 1
  selector:
    matchLabels: {app: echo}
  template:
    metadata:
      labels: {app: echo}
    spec:
      containers:
      - name: echo
        image: example.test/echo:v1
---
apiVersion: v1
kind: Service
metadata:
  name: echo
spec:
  selector: {app: echo}
  ports:
  - port: 80
    targetPort: 8080
`)
	writeFixture(t, root, "overlay/kustomization.yaml", `resources:
- ../base
namespace: e2e
namePrefix: test-
images:
- name: example.test/echo
  newTag: v2
patches:
- target:
    kind: Deployment
    name: echo
  patch: |-
    - op: replace
      path: /spec/replicas
      value: 3
`)
	// Neither kustomize nor kubectl is available, and no kubeconfig is needed.
	t.Setenv("PATH", t.TempDir())
	t.Setenv("KUBECONFIG", filepath.Join(root, "absent-kubeconfig"))
	rendered, err := kustomize.Build(filepath.Join(root, "overlay"))
	if err != nil {
		t.Fatal(err)
	}
	objects, err := decoder.DecodeAll(context.Background(), bytes.NewReader(rendered))
	if err != nil {
		t.Fatal(err)
	}
	if len(objects) != 2 {
		t.Fatalf("got %d objects, want Deployment and Service", len(objects))
	}
	for _, obj := range objects {
		if obj.GetName() != "test-echo" || obj.GetNamespace() != "e2e" {
			t.Fatalf("unexpected metadata: %s/%s", obj.GetNamespace(), obj.GetName())
		}
		switch obj := obj.(type) {
		case *appsv1.Deployment:
			if obj.Spec.Replicas == nil || *obj.Spec.Replicas != 3 {
				t.Fatalf("replica patch missing: %v", obj.Spec.Replicas)
			}
			if got := obj.Spec.Template.Spec.Containers[0].Image; got != "example.test/echo:v2" {
				t.Fatalf("image = %q", got)
			}
		case *corev1.Service:
			if obj.Spec.Ports[0].TargetPort.IntVal != 8080 {
				t.Fatal("Service target port changed")
			}
		default:
			t.Fatalf("unexpected object %T", obj)
		}
	}
}

func TestBuildErrorsIdentifyDirectory(t *testing.T) {
	for _, tc := range []struct {
		name, kustomization string
		missing             bool
	}{
		{name: "missing directory", missing: true},
		{name: "malformed kustomization", kustomization: "resources: ["},
		{name: "missing resource", kustomization: "resources:\n- absent.yaml\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "fixture")
			if !tc.missing {
				writeFixture(t, dir, "kustomization.yaml", tc.kustomization)
			}
			result, err := kustomize.Build(dir)
			if err == nil || !strings.Contains(err.Error(), dir) {
				t.Fatalf("got %v, want error identifying %s", err, dir)
			}
			if result != nil {
				t.Fatalf("unexpected partial output: %s", result)
			}
		})
	}
}
