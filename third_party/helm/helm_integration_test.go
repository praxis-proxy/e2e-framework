//go:build e2e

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

package helm_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/praxis-proxy/e2e-framework/pkg/env"
	"github.com/praxis-proxy/e2e-framework/pkg/envconf"
	"github.com/praxis-proxy/e2e-framework/pkg/envfuncs"
	"github.com/praxis-proxy/e2e-framework/pkg/features"
	"github.com/praxis-proxy/e2e-framework/third_party/helm"
	"github.com/praxis-proxy/e2e-framework/third_party/kind"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

var integrationEnvironment env.Environment

func TestMain(m *testing.M) {
	cfg, err := envconf.NewFromFlags()
	if err != nil {
		panic(err)
	}
	name := envconf.RandomName("helm-sdk", 20)
	integrationEnvironment = env.NewWithConfig(cfg)
	integrationEnvironment.Setup(envfuncs.CreateCluster(kind.NewProvider(), name))
	integrationEnvironment.Finish(envfuncs.DestroyCluster(name))
	os.Exit(integrationEnvironment.Run(m))
}

func TestReleaseLifecycleWithoutExecutable(t *testing.T) {
	integrationEnvironment.Test(t, features.New("Helm SDK release lifecycle").
		Assess("install, upgrade, test, uninstall and reinstall", func(ctx context.Context, t *testing.T, cfg *envconf.Config) context.Context {
			// Cluster provisioning has finished. No operation below can find a Helm executable.
			t.Setenv("PATH", t.TempDir())
			manager := helm.New(cfg.KubeconfigFile())
			namespace := envconf.RandomName("helm-sdk", 20)
			t.Cleanup(func() {
				cleanupCtx, cancel := context.WithTimeout(context.Background(), time.Minute)
				defer cancel()
				ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: namespace}}
				if err := cfg.Client().Resources().Delete(cleanupCtx, ns); err != nil && !apierrors.IsNotFound(err) {
					t.Errorf("delete namespace: %v", err)
				}
			})
			chart := helm.Chart{Release: "example", Chart: localChart(t), Namespace: namespace, CreateNamespace: true, Wait: true, Timeout: time.Minute}
			hook := `apiVersion: v1
kind: ConfigMap
metadata:
  name: example-test
  namespace: {{ .Release.Namespace }}
  annotations:
    helm.sh/hook: test
data:
  result: passed
`
			if err := os.WriteFile(filepath.Join(chart.Chart, "templates", "test.yaml"), []byte(hook), 0600); err != nil {
				t.Fatal(err)
			}
			if err := manager.Upgrade(ctx, chart); err == nil {
				t.Fatal("upgrade of a missing release succeeded")
			}
			chart.Values = map[string]any{"revision": "installed"}
			if err := manager.Install(ctx, chart); err != nil {
				t.Fatal(err)
			}
			if err := manager.Install(ctx, chart); err == nil {
				t.Fatal("duplicate install succeeded")
			}
			assertRevision := func(want string) {
				t.Helper()
				var got corev1.ConfigMap
				if err := cfg.Client().Resources().Get(ctx, "example", namespace, &got); err != nil {
					t.Fatal(err)
				}
				if got.Data["revision"] != want {
					t.Fatalf("revision = %q, want %q", got.Data["revision"], want)
				}
			}
			assertRevision("installed")
			chart.Values["revision"] = "upgraded"
			if err := manager.Upgrade(ctx, chart); err != nil {
				t.Fatal(err)
			}
			assertRevision("upgraded")
			chart.Values["revision"] = "reconciled"
			if _, err := envfuncs.Helm(chart)(ctx, cfg); err != nil {
				t.Fatal(err)
			}
			assertRevision("reconciled")
			if err := manager.Test(chart.Release, namespace, time.Minute); err != nil {
				t.Fatal(err)
			}
			var tested corev1.ConfigMap
			if err := cfg.Client().Resources().Get(ctx, "example-test", namespace, &tested); err != nil {
				t.Fatal(err)
			}
			if tested.Data["result"] != "passed" {
				t.Fatalf("test hook did not run: %+v", tested)
			}
			if err := manager.Uninstall(chart.Release, namespace, time.Minute); err != nil {
				t.Fatal(err)
			}
			var removed corev1.ConfigMap
			if err := cfg.Client().Resources().Get(ctx, "example", namespace, &removed); !apierrors.IsNotFound(err) {
				t.Fatalf("ConfigMap after uninstall: %v", err)
			}
			if err := manager.Test(chart.Release, namespace, time.Minute); err == nil {
				t.Fatal("test of an uninstalled release succeeded")
			}
			chart.Values["revision"] = "reinstalled"
			if err := manager.UpgradeOrInstall(ctx, chart); err != nil {
				t.Fatal(err)
			}
			assertRevision("reinstalled")
			return ctx
		}).Feature())
}
