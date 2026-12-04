//go:build e2e

package basic_test

import (
	"context"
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

func TestConfigMap(t *testing.T) {
	namespace := envconf.RandomName("praxis-example", 24)
	fixture := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: "settings", Namespace: namespace},
		Data:       map[string]string{"message": "hello from praxis"},
	}
	f := features.New("application configuration").
		WithLabel(config.LabelTestSuite, config.TestSuiteDefault).
		Setup(func(ctx context.Context, t *testing.T, cfg *envconf.Config) context.Context {
			// Register cleanup before creating fixtures; it also runs on failure.
			t.Cleanup(func() {
				ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
				defer cancel()
				ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: namespace}}
				if err := cfg.Client().Resources().Delete(ctx, ns); err != nil && !apierrors.IsNotFound(err) {
					t.Errorf("delete test namespace: %v", err)
				}
			})
			return funcs.AsFeaturesFunc(funcs.EnsureNamespace(namespace, nil))(ctx, t, cfg)
		}).
		Setup(funcs.Create(fixture)).
		Assess("configuration is available through the API", func(ctx context.Context, t *testing.T, cfg *envconf.Config) context.Context {
			var got corev1.ConfigMap
			if err := cfg.Client().Resources().Get(ctx, fixture.Name, namespace, &got); err != nil {
				t.Fatal(err)
			}
			if got.Data["message"] != "hello from praxis" {
				t.Fatalf("unexpected configuration: %v", got.Data)
			}
			return ctx
		}).Feature()
	environment.Test(t, f)
}
