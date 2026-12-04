//go:build e2e

package basic_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/praxis-proxy/e2e-framework/pkg/envconf"
	"github.com/praxis-proxy/e2e-framework/pkg/features"
	"github.com/praxis-proxy/e2e-framework/praxis/config"
	"github.com/praxis-proxy/e2e-framework/praxis/funcs"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// TestCRDReinstallation checks retained-cluster setup against a real API server.
func TestCRDReinstallation(t *testing.T) {
	f := features.New("repeatable CRD installation").
		WithLabel(config.LabelTestSuite, config.TestSuiteDefault).
		Assess("a second install reconciles an existing CRD", func(ctx context.Context, t *testing.T, cfg *envconf.Config) context.Context {
			if err := apiextensionsv1.AddToScheme(cfg.Client().Resources().GetScheme()); err != nil {
				t.Fatal(err)
			}
			group := envconf.RandomName("praxis", 20) + ".example.com"
			name := "widgets." + group
			t.Cleanup(func() {
				ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
				defer cancel()
				crd := &apiextensionsv1.CustomResourceDefinition{ObjectMeta: metav1.ObjectMeta{Name: name}}
				if err := cfg.Client().Resources().Delete(ctx, crd); err != nil && !apierrors.IsNotFound(err) {
					t.Errorf("delete test CRD: %v", err)
				}
			})
			dir := t.TempDir()
			for _, revision := range []string{"first", "second"} {
				manifest := fmt.Sprintf(`apiVersion: apiextensions.k8s.io/v1
kind: CustomResourceDefinition
metadata:
  name: %s
  labels:
    praxis.dev/revision: %s
spec:
  group: %s
  names:
    kind: Widget
    plural: widgets
  scope: Namespaced
  versions:
    - name: v1
      served: true
      storage: true
      schema:
        openAPIV3Schema:
          type: object
`, name, revision, group)
				if err := os.WriteFile(filepath.Join(dir, "widgets.yaml"), []byte(manifest), 0600); err != nil {
					t.Fatal(err)
				}
				if _, err := funcs.InstallCRDs(dir)(ctx, cfg); err != nil {
					t.Fatalf("%s install: %v", revision, err)
				}
			}
			var got apiextensionsv1.CustomResourceDefinition
			if err := cfg.Client().Resources().Get(ctx, name, "", &got); err != nil {
				t.Fatal(err)
			}
			if got.Labels["praxis.dev/revision"] != "second" {
				t.Fatalf("reinstall did not reconcile labels: %v", got.Labels)
			}
			return ctx
		}).Feature()
	environment.Test(t, f)
}
