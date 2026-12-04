package config

import (
	"context"
	"flag"
	"reflect"
	"testing"

	"github.com/praxis-proxy/e2e-framework/pkg/env"
	"github.com/praxis-proxy/e2e-framework/pkg/envconf"
	"github.com/praxis-proxy/e2e-framework/pkg/features"
)

func TestSuiteSelectionAndConditionalSetup(t *testing.T) {
	original := flag.CommandLine
	flag.CommandLine = flag.NewFlagSet("test", flag.ContinueOnError)
	t.Cleanup(func() { flag.CommandLine = original })
	e := NewEnvironmentFromFlags()
	var calls []string
	step := func(name string) env.Func {
		return func(ctx context.Context, _ *envconf.Config) (context.Context, error) {
			calls = append(calls, name)
			return ctx, nil
		}
	}
	e.AddDefaultTestSuite(WithAdditionalSetup(nil, step("base")))
	e.AddTestSuite("gateway",
		WithLabelsToSelect(features.Labels{LabelTestSuite: {"gateway"}, "mode": {"default"}}),
		WithAdditionalSetup(func() bool { return false }, step("disabled")),
		WithAdditionalSetup(nil, step("first")),
		WithAdditionalSetup(func() bool { return true }, step("second")),
	)
	if err := flag.CommandLine.Parse([]string{"-test-suite=gateway", "-create-cluster=false", "-cluster-name=retained"}); err != nil {
		t.Fatal(err)
	}
	labels := e.EnrichLabels(features.Labels{"mode": {"custom"}})
	if !reflect.DeepEqual(labels[LabelTestSuite], []string{"gateway"}) || !reflect.DeepEqual(labels["mode"], []string{"custom"}) {
		t.Fatalf("unexpected labels: %v", labels)
	}
	for _, fn := range e.GetSelectedSuiteAdditionalEnvSetup() {
		if _, err := fn(context.Background(), envconf.New()); err != nil {
			t.Fatal(err)
		}
	}
	if !reflect.DeepEqual(calls, []string{"first", "second"}) {
		t.Fatalf("setup order = %v", calls)
	}
	if e.ShouldCreateCluster() || e.ShouldDestroyCluster() || !e.IsKindCluster() || e.GetClusterName() != "retained" {
		t.Fatal("incorrect retained-cluster lifecycle")
	}
	for _, name := range []string{"workers", "runner-output", "cleanup-timeout", "process-wait-delay"} {
		if flag.Lookup(name) != nil {
			t.Errorf("unexpected runner flag %q", name)
		}
	}
}
