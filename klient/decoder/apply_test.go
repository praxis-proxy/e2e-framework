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

package decoder_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/praxis-proxy/e2e-framework/klient/decoder"
	"github.com/praxis-proxy/e2e-framework/klient/k8s"
	"github.com/praxis-proxy/e2e-framework/klient/k8s/resources"
	"github.com/praxis-proxy/e2e-framework/pkg/envconf"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/rest"
)

func applyFieldManager(name string) resources.PatchOption {
	return func(o *metav1.PatchOptions) { o.FieldManager = name }
}

func TestApplyHandlerRequests(t *testing.T) {
	for _, tc := range []struct {
		name                   string
		obj                    k8s.Object
		apiVersion, kind, path string
		force                  bool
	}{
		{
			name:       "typed object without GVK",
			obj:        &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "fixture", Namespace: "workloads"}, Data: map[string]string{"revision": "first"}},
			apiVersion: "v1", kind: "ConfigMap", path: "/api/v1/namespaces/workloads/configmaps/fixture",
		},
		{
			name:       "unregistered custom kind with explicit force and dry run",
			obj:        &unstructured.Unstructured{Object: map[string]any{"apiVersion": "test.example.com/v1", "kind": "Widget", "metadata": map[string]any{"name": "fixture", "namespace": "fixtures"}}},
			apiVersion: "test.example.com/v1", kind: "Widget", path: "/apis/test.example.com/v1/namespaces/fixtures/widgets/fixture", force: true,
		},
		{
			name:       "cluster scoped object",
			obj:        &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "fixture"}},
			apiVersion: "v1", kind: "Namespace", path: "/api/v1/namespaces/fixture",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var patches atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch req.URL.Path {
				case "/api":
					fmt.Fprint(w, `{"kind":"APIVersions","apiVersion":"v1","versions":["v1"]}`)
				case "/apis":
					fmt.Fprint(w, `{"kind":"APIGroupList","apiVersion":"v1","groups":[{"name":"test.example.com","versions":[{"groupVersion":"test.example.com/v1","version":"v1"}],"preferredVersion":{"groupVersion":"test.example.com/v1","version":"v1"}}]}`)
				case "/api/v1":
					fmt.Fprint(w, `{"kind":"APIResourceList","apiVersion":"v1","groupVersion":"v1","resources":[{"name":"configmaps","kind":"ConfigMap","namespaced":true},{"name":"namespaces","kind":"Namespace","namespaced":false}]}`)
				case "/apis/test.example.com/v1":
					fmt.Fprint(w, `{"kind":"APIResourceList","apiVersion":"v1","groupVersion":"test.example.com/v1","resources":[{"name":"widgets","kind":"Widget","namespaced":true}]}`)
				default:
					if req.Method != http.MethodPatch || req.URL.Path != tc.path {
						t.Errorf("unexpected request: %s %s", req.Method, req.URL)
						http.NotFound(w, req)
						return
					}
					patches.Add(1)
					if req.Header.Get("Content-Type") != "application/apply-patch+yaml" || req.URL.Query().Get("fieldManager") != "decoder-test" {
						t.Errorf("not an apply request: headers=%v query=%s", req.Header, req.URL.RawQuery)
					}
					wantForce, wantDryRun := "", ""
					if tc.force {
						wantForce, wantDryRun = "true", metav1.DryRunAll
					}
					if req.URL.Query().Get("force") != wantForce || req.URL.Query().Get("dryRun") != wantDryRun {
						t.Errorf("unexpected options: %s", req.URL.RawQuery)
					}
					var body map[string]any
					if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
						t.Error(err)
						return
					}
					if body["apiVersion"] != tc.apiVersion || body["kind"] != tc.kind {
						t.Errorf("missing type metadata: %v", body)
					}
					metadata := body["metadata"].(map[string]any)
					if _, ok := metadata["resourceVersion"]; ok {
						t.Error("server-owned fields leaked into the next apply")
					}
					if namespace, _ := metadata["namespace"].(string); namespace != tc.obj.GetNamespace() {
						t.Errorf("namespace changed: %q", namespace)
					}
					metadata["resourceVersion"] = "server-owned"
					if err := json.NewEncoder(w).Encode(body); err != nil {
						t.Error(err)
					}
				}
			}))
			defer server.Close()
			r, err := resources.New(&rest.Config{Host: server.URL})
			if err != nil {
				t.Fatal(err)
			}
			opts := []resources.PatchOption{applyFieldManager("decoder-test")}
			if tc.force {
				opts = append(opts, func(o *metav1.PatchOptions) { force := true; o.Force = &force; o.DryRun = []string{metav1.DryRunAll} })
			}
			apply := decoder.ApplyHandler(r, opts...)
			before := tc.obj.DeepCopyObject()
			for range 2 {
				if err := apply(t.Context(), tc.obj); err != nil {
					t.Fatal(err)
				}
			}
			if patches.Load() != 2 {
				t.Fatalf("patches = %d, want 2", patches.Load())
			}
			if !reflect.DeepEqual(before, tc.obj) {
				t.Fatalf("apply mutated its input: before=%+v after=%+v", before, tc.obj)
			}
		})
	}
}

func TestApplyHandlerHonorsCancellation(t *testing.T) {
	r, err := resources.New(&rest.Config{Host: "http://127.0.0.1:1"})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err = decoder.ApplyHandler(r, applyFieldManager("decoder-test"))(ctx, &corev1.ConfigMap{})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want cancellation without an API call", err)
	}
}

func TestApplyHandlerReconcilesAndRespectsOwnership(t *testing.T) {
	r, err := resources.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	namespace := envconf.RandomName("decoder-apply", 24)
	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: namespace}}
	if err := r.Create(ctx, ns); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cleanupCtx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		if err := r.Delete(cleanupCtx, ns); err != nil && !apierrors.IsNotFound(err) {
			t.Errorf("delete namespace: %v", err)
		}
	})
	owner := decoder.ApplyHandler(r, applyFieldManager("decoder-owner"))
	other := decoder.ApplyHandler(r, applyFieldManager("decoder-other"))
	dir := t.TempDir()
	first := fmt.Sprintf("apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: fixture\n  namespace: %s\ndata:\n  revision: first\n  removed: old\n---\napiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: other\n  namespace: %s\n", namespace, namespace)
	if err := os.WriteFile(filepath.Join(dir, "fixtures.yaml"), []byte(first), 0600); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := decoder.DecodeEachFile(ctx, os.DirFS(dir), "*.yaml", owner); err != nil {
			t.Fatal(err)
		}
	}
	if err := other(ctx, &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "fixture", Namespace: namespace}, Data: map[string]string{"external": "preserved"}}); err != nil {
		t.Fatal(err)
	}
	second := fmt.Sprintf("apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: fixture\n  namespace: %s\ndata:\n  revision: second\n", namespace)
	if err := decoder.DecodeEach(ctx, strings.NewReader(second), owner); err != nil {
		t.Fatal(err)
	}
	var got corev1.ConfigMap
	if err := r.Get(ctx, "fixture", namespace, &got); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got.Data, map[string]string{"revision": "second", "external": "preserved"}) {
		t.Fatalf("reconciled data = %v", got.Data)
	}
	takeover := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "fixture", Namespace: namespace}, Data: map[string]string{"revision": "third"}}
	if err := other(ctx, takeover); !apierrors.IsConflict(err) {
		t.Fatalf("ownership conflict = %v", err)
	}
	force := true
	forced := decoder.ApplyHandler(r, applyFieldManager("decoder-other"), func(o *metav1.PatchOptions) { o.Force = &force })
	if err := forced(ctx, takeover); err != nil {
		t.Fatal(err)
	}
	if err := r.Get(ctx, "fixture", namespace, &got); err != nil {
		t.Fatal(err)
	}
	if got.Data["revision"] != "third" {
		t.Fatalf("forced apply data = %v", got.Data)
	}
	dryRun := decoder.ApplyHandler(r, applyFieldManager("decoder-dry-run"), func(o *metav1.PatchOptions) { o.DryRun = []string{metav1.DryRunAll} })
	if err := dryRun(ctx, &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "preview", Namespace: namespace}}); err != nil {
		t.Fatal(err)
	}
	if err := r.Get(ctx, "preview", namespace, &corev1.ConfigMap{}); !apierrors.IsNotFound(err) {
		t.Fatalf("dry run persisted an object: %v", err)
	}
}
