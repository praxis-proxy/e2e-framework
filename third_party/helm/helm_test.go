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
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/praxis-proxy/e2e-framework/third_party/helm"
	helmchart "helm.sh/helm/v3/pkg/chart"
	"helm.sh/helm/v3/pkg/chartutil"
	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/yaml"
)

const configMapTemplate = `apiVersion: v1
kind: ConfigMap
metadata:
  name: {{ .Release.Name }}
  namespace: {{ .Release.Namespace }}
data:
  revision: {{ .Values.revision | quote }}
  chart-version: {{ .Chart.Version | quote }}
`

func localChart(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "templates"), 0700); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{
		"Chart.yaml":               "apiVersion: v2\nname: example\nversion: 0.1.0\n",
		"templates/configmap.yaml": configMapTemplate,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestTemplateWithoutExecutableOrCluster(t *testing.T) {
	chart := localChart(t)
	t.Setenv("PATH", t.TempDir())
	manager := helm.New(filepath.Join(t.TempDir(), "missing-kubeconfig"))
	manifest, err := manager.Template(context.Background(), helm.Chart{
		Release: "example", Chart: chart, Namespace: "test-system", Values: map[string]any{"revision": "first"},
	})
	if err != nil {
		t.Fatal(err)
	}
	var got corev1.ConfigMap
	if err := yaml.Unmarshal([]byte(manifest), &got); err != nil {
		t.Fatal(err)
	}
	if got.Name != "example" || got.Namespace != "test-system" || got.Data["revision"] != "first" || got.Data["chart-version"] != "0.1.0" {
		t.Fatalf("unexpected rendered ConfigMap: %+v", got)
	}
}

func TestTemplateResolvesPinnedRepositoryChart(t *testing.T) {
	dir := t.TempDir()
	for _, version := range []string{"0.1.0", "0.2.0"} {
		ch := &helmchart.Chart{
			Metadata:  &helmchart.Metadata{APIVersion: "v2", Name: "example", Version: version},
			Templates: []*helmchart.File{{Name: "templates/configmap.yaml", Data: []byte(configMapTemplate)}},
		}
		if _, err := chartutil.Save(ch, dir); err != nil {
			t.Fatal(err)
		}
	}
	index := `apiVersion: v1
entries:
  example:
    - apiVersion: v2
      name: example
      version: 0.2.0
      urls: [example-0.2.0.tgz]
    - apiVersion: v2
      name: example
      version: 0.1.0
      urls: [example-0.1.0.tgz]
`
	if err := os.WriteFile(filepath.Join(dir, "index.yaml"), []byte(index), 0600); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.FileServer(http.Dir(dir)))
	defer server.Close()
	t.Setenv("HELM_CACHE_HOME", t.TempDir())
	t.Setenv("HELM_CONFIG_HOME", t.TempDir())
	manifest, err := helm.New("").Template(context.Background(), helm.Chart{
		Release: "example", Chart: "example", RepoURL: server.URL, Version: "0.1.0",
	})
	if err != nil {
		t.Fatal(err)
	}
	var got corev1.ConfigMap
	if err := yaml.Unmarshal([]byte(manifest), &got); err != nil {
		t.Fatal(err)
	}
	if got.Data["chart-version"] != "0.1.0" || got.Namespace != "default" {
		t.Fatalf("unexpected manifest: %s", manifest)
	}
}

func TestCanceledOperationsDoNotLoadCharts(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	manager := helm.New("")
	chart := helm.Chart{Release: "example", Chart: "missing"}
	for name, operation := range map[string]func(context.Context, helm.Chart) error{
		"install": manager.Install, "upgrade": manager.Upgrade, "upgrade-or-install": manager.UpgradeOrInstall,
	} {
		t.Run(name, func(t *testing.T) {
			if err := operation(ctx, chart); !errors.Is(err, context.Canceled) {
				t.Fatalf("error = %v", err)
			}
		})
	}
	if _, err := manager.Template(ctx, chart); !errors.Is(err, context.Canceled) {
		t.Fatalf("template error = %v", err)
	}
}

func TestInvalidChartsFailBeforeConnecting(t *testing.T) {
	for i, chart := range []helm.Chart{
		{Release: "example"},
		{Chart: "missing"},
		{Release: "example", Chart: "missing", Timeout: -1},
	} {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			manager := helm.New(filepath.Join(t.TempDir(), "missing-kubeconfig"))
			for _, operation := range []func(context.Context, helm.Chart) error{manager.Install, manager.Upgrade, manager.UpgradeOrInstall} {
				if err := operation(context.Background(), chart); err == nil {
					t.Fatal("invalid chart was accepted")
				}
			}
		})
	}
}
