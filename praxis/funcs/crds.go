package funcs

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/praxis-proxy/e2e-framework/klient/decoder"
	"github.com/praxis-proxy/e2e-framework/klient/k8s"
	"github.com/praxis-proxy/e2e-framework/pkg/env"
	"github.com/praxis-proxy/e2e-framework/pkg/envconf"
)

// InstallCRDs server-side-applies every given CRD directory and waits for each applied CRD to report
// Established, so the manager's/istio's REST mapper resolves every kind on first
// use (avoids the discovery-race retry storm). Paths are relative to the test
// package working directory.
func InstallCRDs(dirs ...string) env.Func {
	return func(ctx context.Context, cfg *envconf.Config) (context.Context, error) {
		r, err := newResources(cfg)
		if err != nil {
			return ctx, fmt.Errorf("new resources client: %w", err)
		}
		var names []string
		apply := ssaHandler(r)
		handler := func(ctx context.Context, obj k8s.Object) error {
			gvk := obj.GetObjectKind().GroupVersionKind()
			if gvk.Group != "apiextensions.k8s.io" || gvk.Kind != "CustomResourceDefinition" {
				return fmt.Errorf("expected CustomResourceDefinition, got %s", gvk)
			}
			if err := apply(ctx, obj); err != nil {
				return err
			}
			names = append(names, obj.GetName())
			return nil
		}
		for _, dir := range dirs {
			if err := decoder.DecodeEachFile(ctx, os.DirFS(dir), "*.yaml", handler); err != nil {
				return ctx, fmt.Errorf("apply CRDs from %s: %w", dir, err)
			}
		}
		return ctx, waitCRDsEstablished(ctx, r, 60*time.Second, names...)
	}
}
