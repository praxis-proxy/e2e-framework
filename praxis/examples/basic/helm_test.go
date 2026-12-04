//go:build e2e

package basic_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/praxis-proxy/e2e-framework/pkg/envconf"
	"github.com/praxis-proxy/e2e-framework/pkg/features"
	"github.com/praxis-proxy/e2e-framework/praxis/config"
	"github.com/praxis-proxy/e2e-framework/praxis/funcs"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestHelmInstallAndUpgrade(t *testing.T) {
	environment.Test(t, features.New("repeatable Helm installation").
		WithLabel(config.LabelTestSuite, config.TestSuiteDefault).
		Assess("upgrade reconciles release values", func(ctx context.Context, t *testing.T, cfg *envconf.Config) context.Context {
			namespace := envconf.RandomName("praxis-helm", 24)
			t.Cleanup(func() {
				cleanupCtx, cancel := context.WithTimeout(context.Background(), time.Minute)
				defer cancel()
				ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: namespace}}
				if err := cfg.Client().Resources().Delete(cleanupCtx, ns); err != nil && !apierrors.IsNotFound(err) {
					t.Errorf("delete namespace: %v", err)
				}
			})
			chart := t.TempDir()
			if err := os.Mkdir(filepath.Join(chart, "templates"), 0700); err != nil {
				t.Fatal(err)
			}
			for name, contents := range map[string]string{
				"Chart.yaml":               "apiVersion: v2\nname: smoke\nversion: 0.1.0\n",
				"templates/configmap.yaml": "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: settings\ndata:\n  revision: {{ .Values.revision | quote }}\n",
			} {
				if err := os.WriteFile(filepath.Join(chart, name), []byte(contents), 0600); err != nil {
					t.Fatal(err)
				}
			}
			for _, revision := range []string{"first", "second"} {
				install := funcs.Helm(funcs.HelmChart{Release: "smoke", Chart: chart, Namespace: namespace, CreateNamespace: true, Wait: true, Timeout: time.Minute, Values: map[string]any{"revision": revision}})
				if _, err := install(ctx, cfg); err != nil {
					t.Fatalf("%s Helm operation: %v", revision, err)
				}
				var got corev1.ConfigMap
				if err := cfg.Client().Resources().Get(ctx, "settings", namespace, &got); err != nil {
					t.Fatal(err)
				}
				if got.Data["revision"] != revision {
					t.Fatalf("revision = %q, want %q", got.Data["revision"], revision)
				}
			}
			return ctx
		}).Feature())
}
