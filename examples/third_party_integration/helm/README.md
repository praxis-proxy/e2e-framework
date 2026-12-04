# Helm integration

These examples use the Helm v3 Go SDK through `third_party/helm`. They require
Docker and Kind, and do not require the Helm executable.

`TestLocalHelmChartWorkflow` installs [a local chart](testdata/example_chart), waits
for its Deployment, and runs its Helm test hooks.

`TestHelmChartRepoWorkflow` resolves a pinned nginx chart directly from its
repository URL, installs it, verifies its Deployment, runs its test hooks, and
uninstalls the release. It does not create or modify repository aliases.

From this directory:

```sh
go test -count=1 -timeout=15m -v
```

See the [Helm package documentation](../../../third_party/helm/README.md) for the
structured chart API and migration from the old CLI manager.
