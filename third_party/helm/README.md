# Helm SDK integration

This package runs Helm v3 operations in-process. No Helm executable or repository
alias setup is required. Charts may be local directories, packaged archives,
repository chart names with a `RepoURL`, or OCI references. Remote chart versions
should be pinned for repeatable tests.

```go
manager := helm.New(cfg.KubeconfigFile())
chart := helm.Chart{
    Release: "controller",
    Chart: "controller",
    RepoURL: "https://charts.example.com",
    Version: "1.2.3",
    Namespace: "test-system",
    CreateNamespace: true,
    Values: map[string]any{"replicaCount": 1},
    Wait: true,
    Timeout: 3 * time.Minute,
}
err := manager.UpgradeOrInstall(ctx, chart)
```

Use `Install` to require a new release, `Upgrade` to require an existing release,
and `UpgradeOrInstall` for repeatable environment setup. `Template` returns YAML
without contacting Kubernetes. `Test(name, namespace, timeout)` runs release test
hooks; `Uninstall(name, namespace, timeout)` removes a release and waits for
resource deletion. Helm v3's test and uninstall actions do not expose context
cancellation. Install, upgrade, and rendering accept a context; remote chart
resolution uses Helm's downloader and is not context-aware.

An empty namespace means `default`. Zero timeout means five minutes. Releases
are stored as Kubernetes Secrets in their release namespace. Repository and OCI
credentials use Helm's standard configuration.

For environment setup, use the adapter in `pkg/envfuncs`:

```go
environment.Setup(envfuncs.Helm(chart))
```

## Migration from the executable manager

This is a breaking replacement of the previous CLI-based API:

| Previous API | SDK replacement |
| --- | --- |
| `RunInstall(opts...)` | `Install(ctx, Chart{...})` |
| `RunUpgrade(opts...)` | `Upgrade(ctx, Chart{...})` |
| Upgrade with `--install` | `UpgradeOrInstall(ctx, Chart{...})` |
| `RunTemplate(opts...)` | `Template(ctx, Chart{...})`, returning rendered YAML |
| `RunTest(opts...)` | `Test(name, namespace, timeout)` |
| `RunUninstall(opts...)` | `Uninstall(name, namespace, timeout)` |
| `RunRepo` and repository aliases | Set `Chart` and `RepoURL` directly |
| `WithArgs("--set", ...)` | Structured `Values` maps; nested keys use nested maps |
| `WithTimeout("3m")` | `Timeout: 3 * time.Minute` |
| `WithPath(...)` | Removed; no executable is invoked |

`Chart.Release` is always the release name; `Chart.Chart` identifies the chart.
CLI options are not parsed or silently ignored. Features not represented by this
API can be implemented with Helm's SDK directly.

Dockyard's `HelmChart` is now `helm.Chart`. Its environment callback is
`envfuncs.Helm`, and its operation is `Manager.UpgradeOrInstall`.

Run unit tests with `go test -race ./third_party/helm`. Live lifecycle coverage
runs with `go test -tags=e2e ./third_party/helm -count=1 -timeout=10m` and requires
Docker and Kind.
