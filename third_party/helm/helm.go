/*
Copyright 2021 The Kubernetes Authors.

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

// Package helm manages chart releases through the Helm v3 Go SDK.
// It does not require the helm executable or persistent repository aliases.
package helm

import (
	"context"
	"errors"
	"fmt"
	"time"

	"helm.sh/helm/v3/pkg/action"
	helmchart "helm.sh/helm/v3/pkg/chart"
	"helm.sh/helm/v3/pkg/chart/loader"
	"helm.sh/helm/v3/pkg/chartutil"
	"helm.sh/helm/v3/pkg/cli"
	"helm.sh/helm/v3/pkg/registry"
	"helm.sh/helm/v3/pkg/storage/driver"
	"k8s.io/cli-runtime/pkg/genericclioptions"
	"k8s.io/klog/v2"
)

const defaultTimeout = 5 * time.Minute

// Chart describes a release and the chart to install, upgrade, or render.
type Chart struct {
	Release string
	// Chart is a local directory, chart archive, chart name within RepoURL, or OCI reference.
	Chart string
	// RepoURL resolves Chart directly, without registering a repository alias.
	RepoURL string
	// Version pins a remote chart version. Empty selects the latest matching version.
	Version string
	// Namespace defaults to "default".
	Namespace string
	// CreateNamespace creates the namespace during installation only.
	CreateNamespace bool
	Values          map[string]any
	Wait            bool
	// Timeout bounds readiness waits and hooks. Zero uses five minutes.
	Timeout time.Duration
}

// Manager operates on the cluster selected by a kubeconfig file.
// Each operation initializes its own Helm actions and release storage.
type Manager struct{ kubeconfig string }

// New selects a kubeconfig file. Empty uses the normal Kubernetes configuration lookup.
func New(kubeconfig string) *Manager { return &Manager{kubeconfig: kubeconfig} }

// Install creates a release. It fails if the release already exists.
func (m *Manager) Install(ctx context.Context, c Chart) error {
	c, err := prepare(ctx, c)
	if err != nil {
		return err
	}
	cfg, settings, err := m.configuration(c.Namespace)
	if err != nil {
		return err
	}
	return install(ctx, cfg, settings, c)
}

// Upgrade updates an existing release. It fails if the release does not exist.
func (m *Manager) Upgrade(ctx context.Context, c Chart) error {
	c, err := prepare(ctx, c)
	if err != nil {
		return err
	}
	cfg, settings, err := m.configuration(c.Namespace)
	if err != nil {
		return err
	}
	return upgrade(ctx, cfg, settings, c)
}

// UpgradeOrInstall upgrades an existing release, or installs a missing release.
// Other history errors are returned rather than treated as a missing release.
func (m *Manager) UpgradeOrInstall(ctx context.Context, c Chart) error {
	c, err := prepare(ctx, c)
	if err != nil {
		return err
	}
	cfg, settings, err := m.configuration(c.Namespace)
	if err != nil {
		return err
	}
	history := action.NewHistory(cfg)
	history.Max = 1
	if _, err := history.Run(c.Release); errors.Is(err, driver.ErrReleaseNotFound) {
		return install(ctx, cfg, settings, c)
	} else if err != nil {
		return fmt.Errorf("helm history %s: %w", c.Release, err)
	}
	return upgrade(ctx, cfg, settings, c)
}

// Template renders a chart locally without contacting the Kubernetes API server.
// The result includes resource and hook manifests; no hooks are executed.
func (m *Manager) Template(ctx context.Context, c Chart) (string, error) {
	c, err := prepare(ctx, c)
	if err != nil {
		return "", err
	}
	cfg, settings, err := m.configuration(c.Namespace)
	if err != nil {
		return "", err
	}
	run := action.NewInstall(cfg)
	run.ReleaseName, run.Namespace = c.Release, c.Namespace
	run.ClientOnly, run.DryRun = true, true
	run.Timeout = c.Timeout
	ch, err := loadChart(&run.ChartPathOptions, settings, c)
	if err != nil {
		return "", err
	}
	rel, err := run.RunWithContext(ctx, ch, c.Values)
	if err != nil {
		return "", fmt.Errorf("helm template %s: %w", c.Release, err)
	}
	manifest := rel.Manifest
	for _, hook := range rel.Hooks {
		manifest += "\n---\n" + hook.Manifest
	}
	return manifest, nil
}

// Uninstall deletes a release and its history, waiting for resource deletion.
// Zero timeout uses five minutes. Helm v3 does not expose a context-aware uninstall action.
func (m *Manager) Uninstall(name, namespace string, timeout time.Duration) error {
	namespace, timeout, err := releaseOptions(name, namespace, timeout)
	if err != nil {
		return err
	}
	cfg, _, err := m.configuration(namespace)
	if err != nil {
		return err
	}
	run := action.NewUninstall(cfg)
	run.Wait, run.Timeout = true, timeout
	if _, err := run.Run(name); err != nil {
		return fmt.Errorf("helm uninstall %s: %w", name, err)
	}
	return nil
}

// Test runs a release's test hooks. Zero timeout uses five minutes.
// Helm v3 does not expose a context-aware test action.
func (m *Manager) Test(name, namespace string, timeout time.Duration) error {
	namespace, timeout, err := releaseOptions(name, namespace, timeout)
	if err != nil {
		return err
	}
	cfg, _, err := m.configuration(namespace)
	if err != nil {
		return err
	}
	run := action.NewReleaseTesting(cfg)
	run.Timeout = timeout
	if _, err := run.Run(name); err != nil {
		return fmt.Errorf("helm test %s: %w", name, err)
	}
	return nil
}

func prepare(ctx context.Context, c Chart) (Chart, error) {
	if err := ctx.Err(); err != nil {
		return c, err
	}
	if c.Chart == "" {
		return c, errors.New("helm: chart is required")
	}
	var err error
	c.Namespace, c.Timeout, err = releaseOptions(c.Release, c.Namespace, c.Timeout)
	return c, err
}

func releaseOptions(name, namespace string, timeout time.Duration) (string, time.Duration, error) {
	if err := chartutil.ValidateReleaseName(name); err != nil {
		return "", 0, fmt.Errorf("helm release: %w", err)
	}
	if timeout < 0 {
		return "", 0, errors.New("helm: timeout must not be negative")
	}
	if namespace == "" {
		namespace = "default"
	}
	if timeout == 0 {
		timeout = defaultTimeout
	}
	return namespace, timeout, nil
}

func install(ctx context.Context, cfg *action.Configuration, settings *cli.EnvSettings, c Chart) error {
	run := action.NewInstall(cfg)
	run.ReleaseName, run.Namespace = c.Release, c.Namespace
	run.CreateNamespace, run.Wait, run.Timeout = c.CreateNamespace, c.Wait, c.Timeout
	ch, err := loadChart(&run.ChartPathOptions, settings, c)
	if err != nil {
		return err
	}
	if _, err := run.RunWithContext(ctx, ch, c.Values); err != nil {
		return fmt.Errorf("helm install %s: %w", c.Release, err)
	}
	return nil
}

func upgrade(ctx context.Context, cfg *action.Configuration, settings *cli.EnvSettings, c Chart) error {
	run := action.NewUpgrade(cfg)
	run.Namespace, run.Wait, run.Timeout = c.Namespace, c.Wait, c.Timeout
	ch, err := loadChart(&run.ChartPathOptions, settings, c)
	if err != nil {
		return err
	}
	if _, err := run.RunWithContext(ctx, c.Release, ch, c.Values); err != nil {
		return fmt.Errorf("helm upgrade %s: %w", c.Release, err)
	}
	return nil
}

func loadChart(opts *action.ChartPathOptions, settings *cli.EnvSettings, c Chart) (*helmchart.Chart, error) {
	opts.RepoURL, opts.Version = c.RepoURL, c.Version
	path, err := opts.LocateChart(c.Chart, settings)
	if err != nil {
		return nil, fmt.Errorf("locate chart %q: %w", c.Chart, err)
	}
	ch, err := loader.Load(path)
	if err != nil {
		return nil, fmt.Errorf("load chart %q: %w", path, err)
	}
	return ch, nil
}

func (m *Manager) configuration(namespace string) (*action.Configuration, *cli.EnvSettings, error) {
	settings := cli.New()
	settings.KubeConfig = m.kubeconfig
	settings.SetNamespace(namespace)
	flags := genericclioptions.NewConfigFlags(false)
	// Keep the getter independent of the manager so concurrent operations do not mutate it.
	kubeconfig, ns := m.kubeconfig, namespace
	flags.KubeConfig, flags.Namespace = &kubeconfig, &ns
	cfg := new(action.Configuration)
	if err := cfg.Init(flags, namespace, "secret", klog.V(4).Infof); err != nil {
		return nil, nil, fmt.Errorf("init helm configuration: %w", err)
	}
	registryClient, err := registry.NewClient(registry.ClientOptCredentialsFile(settings.RegistryConfig))
	if err != nil {
		return nil, nil, fmt.Errorf("init helm registry client: %w", err)
	}
	cfg.RegistryClient = registryClient
	return cfg, settings, nil
}
