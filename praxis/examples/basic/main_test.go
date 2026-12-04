//go:build e2e

package basic_test

import (
	"flag"
	"fmt"
	"os"
	"testing"

	"github.com/praxis-proxy/e2e-framework/klient/conf"
	"github.com/praxis-proxy/e2e-framework/pkg/env"
	"github.com/praxis-proxy/e2e-framework/pkg/envconf"
	"github.com/praxis-proxy/e2e-framework/pkg/features"
	"github.com/praxis-proxy/e2e-framework/praxis/config"
)

var environment = config.NewEnvironmentFromFlags()

func TestMain(m *testing.M) {
	cfg, err := envconf.NewFromFlags()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	environment.AddDefaultTestSuite(config.WithLabelsToSelect(features.Labels{
		config.LabelTestSuite: {config.TestSuiteDefault},
	}))
	if selected := flag.Lookup("test-suite").Value.String(); selected != config.TestSuiteDefault {
		fmt.Fprintf(os.Stderr, "unknown test suite %q (available: base)\n", selected)
		os.Exit(1)
	}

	var setup, finish []env.Func
	if environment.ShouldCreateCluster() {
		setup = append(setup, environment.CreateClusterFunc())
		if environment.ShouldDestroyCluster() {
			finish = append(finish, environment.DestroyClusterFunc())
		}
	} else if cfg.KubeconfigFile() == "" {
		// Preserve an explicit -kubeconfig; otherwise use KUBECONFIG/defaults.
		cfg.WithKubeconfigFile(conf.ResolveKubeConfigFile())
	}
	cfg.WithLabels(environment.EnrichLabels(cfg.Labels()))
	environment.SetEnvironment(env.NewWithConfig(cfg))
	// A product adds its Deps chain here, after flags have been parsed:
	// if environment.ShouldInstallDeps() { setup = append(setup, productDeps()...) }
	// This smoke test needs only Kubernetes, so it has no add-ons to install.
	// Suite setup is composed with the ordinary upstream environment lifecycle.
	setup = append(setup, environment.GetSelectedSuiteAdditionalEnvSetup()...)
	environment.Setup(setup...)
	environment.Finish(finish...)
	os.Exit(environment.Run(m))
}
