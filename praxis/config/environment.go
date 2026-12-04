// Package config holds the shared e2e Environment: flag-driven cluster lifecycle
// plus a test-suite/label system over github.com/praxis-proxy/e2e-framework, modeled on
// Crossplane's test/e2e/config. It is generic and product-agnostic — a consumer's
// TestMain builds an Environment, registers suites, and composes setup from the
// reusable helpers in package funcs; the consumer owns its control plane, CRD
// types and dependency stack directly (no framework-level seam).
package config

import (
	"cmp"
	"flag"
	"os"

	"github.com/praxis-proxy/e2e-framework/pkg/env"
	"github.com/praxis-proxy/e2e-framework/pkg/envconf"
	"github.com/praxis-proxy/e2e-framework/pkg/envfuncs"
	"github.com/praxis-proxy/e2e-framework/pkg/features"
	"github.com/praxis-proxy/e2e-framework/support/kind"
)

// LabelTestSuite is the feature label used for suite selection.
const LabelTestSuite = "test-suite"

// TestSuiteDefault is the base suite key/value for LabelTestSuite.
const TestSuiteDefault = "base"

const testSuiteFlag = "test-suite"

// Environment is the e2e configuration; it embeds the e2e-framework environment
// so it IS an env.Environment with extra, domain-aware methods.
type Environment struct {
	env.Environment

	createCluster  *bool
	destroyCluster *bool
	installDeps    *bool
	clusterName    *string
	gatewayAPIVer  *string
	metalLBVer     *string

	selected *selectedTestSuite
	suites   map[string]testSuite
}

// selectedTestSuite implements flag.Value to distinguish unset from empty.
type selectedTestSuite struct {
	name string
	set  bool
}

func (s *selectedTestSuite) String() string {
	if !s.set {
		return TestSuiteDefault
	}
	return s.name
}

func (s *selectedTestSuite) Set(v string) error {
	s.name, s.set = v, true
	return nil
}

// testSuite selects feature labels and additional environment setup.
type testSuite struct {
	additionalFns  []conditionalSetupFunc
	labelsToSelect features.Labels
}

// conditionalSetupFunc gates env.Funcs behind a runtime condition.
type conditionalSetupFunc struct {
	condition func() bool
	fns       []env.Func
}

// NewEnvironmentFromFlags registers the flags but does not parse them (the
// caller does, in TestMain).
func NewEnvironmentFromFlags() Environment {
	e := Environment{suites: map[string]testSuite{}}
	e.createCluster = flag.Bool("create-cluster", true, "create a kind cluster before running (false: use the current kubeconfig)")
	e.destroyCluster = flag.Bool("destroy-cluster", true, "destroy the kind cluster when tests complete")
	e.installDeps = flag.Bool("install-deps", true, "install the dependency stack (cluster add-ons, CRDs, images, shared infra)")
	e.clusterName = flag.String("cluster-name", "", "kind cluster name (random if empty)")
	e.gatewayAPIVer = flag.String("gateway-api-version", cmp.Or(os.Getenv("AIGW_GATEWAY_API_VERSION"), "v1.2.1"), "Gateway API release for the CRD bundle")
	e.metalLBVer = flag.String("metallb-version", cmp.Or(os.Getenv("AIGW_METALLB_VERSION"), "v0.14.9"), "metallb release for the LoadBalancer IP pool")
	e.selected = &selectedTestSuite{}
	flag.Var(e.selected, testSuiteFlag, "test suite defining environment setup and tests to run")
	return e
}

// --- suite registration (mirrors Crossplane's Add*TestSuite + Option) --------

// Option configures a testSuite.
type Option func(*testSuite)

// WithLabelsToSelect sets the labels a suite selects when chosen.
func WithLabelsToSelect(l features.Labels) Option {
	return func(s *testSuite) { s.labelsToSelect = l }
}

// WithAdditionalSetup adds env.Funcs run (when condition holds) if the suite is selected.
func WithAdditionalSetup(condition func() bool, fns ...env.Func) Option {
	return func(s *testSuite) {
		s.additionalFns = append(s.additionalFns, conditionalSetupFunc{condition: condition, fns: fns})
	}
}

// AddDefaultTestSuite registers the base suite.
func (e *Environment) AddDefaultTestSuite(opts ...Option) {
	e.AddTestSuite(TestSuiteDefault, opts...)
}

// AddTestSuite registers a named suite (call from a test file's init()).
func (e *Environment) AddTestSuite(name string, opts ...Option) {
	s := testSuite{}
	for _, o := range opts {
		o(&s)
	}
	e.suites[name] = s
}

// EnrichLabels merges the selected suite's labelsToSelect into the caller's
// labels (user-provided values win).
func (e *Environment) EnrichLabels(labels features.Labels) features.Labels {
	if labels == nil {
		labels = features.Labels{}
	}
	for k, v := range e.suites[e.selected.String()].labelsToSelect {
		if _, exists := labels[k]; !exists {
			labels[k] = v
		}
	}
	return labels
}

// GetSelectedSuiteAdditionalEnvSetup returns the selected suite's conditional
// setup functions. Register these with Setup after parsing flags.
func (e *Environment) GetSelectedSuiteAdditionalEnvSetup() []env.Func {
	return e.suites[e.selected.String()].additionalSetup()
}

func (s testSuite) additionalSetup() []env.Func {
	var fns []env.Func
	for _, c := range s.additionalFns {
		if c.condition == nil || c.condition() {
			fns = append(fns, c.fns...)
		}
	}
	return fns
}

// SetEnvironment sets the wrapped e2e-framework environment.
func (e *Environment) SetEnvironment(inner env.Environment) { e.Environment = inner }

// --- accessors ---------------------------------------------------------------

func (e *Environment) IsKindCluster() bool { return *e.createCluster || *e.clusterName != "" }

func (e *Environment) GetClusterName() string {
	if !e.IsKindCluster() {
		return ""
	}
	if *e.clusterName == "" {
		name := envconf.RandomName("praxis", 24)
		e.clusterName = &name
	}
	return *e.clusterName
}

func (e *Environment) ShouldCreateCluster() bool  { return *e.createCluster }
func (e *Environment) ShouldDestroyCluster() bool { return *e.createCluster && *e.destroyCluster }
func (e *Environment) ShouldInstallDeps() bool    { return *e.installDeps }
func (e *Environment) MetalLBVersion() string     { return *e.metalLBVer }
func (e *Environment) GatewayAPIVersion() string  { return *e.gatewayAPIVer }

// --- setup composition -------------------------------------------------------

// CreateClusterFunc returns the cluster-create env.Func (kind).
func (e *Environment) CreateClusterFunc() env.Func {
	return envfuncs.CreateCluster(kind.NewProvider(), e.GetClusterName())
}

// DestroyClusterFunc returns the cluster-destroy env.Func.
func (e *Environment) DestroyClusterFunc() env.Func {
	return envfuncs.DestroyCluster(e.GetClusterName())
}
