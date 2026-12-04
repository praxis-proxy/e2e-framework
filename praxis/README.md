# Praxis additions

This fork combines upstream e2e-framework with the reusable parts of
[praxis-proxy/dockyard](https://github.com/praxis-proxy/dockyard). It uses its own
Go module path. Consumers import the fork directly; no `replace` is needed.

```sh
go get github.com/praxis-proxy/e2e-framework@main
```

Commit the resolved version and checksums. Use a tagged fork release when one is
available. Use fork imports consistently, including `pkg/env`, `pkg/envconf`,
`pkg/features`, and `klient`; upstream and fork types are distinct Go types.

| Package | Purpose |
| --- | --- |
| `praxis/funcs` | Helm SDK install/upgrade, manifests, CRDs, Kustomize, add-on installers, images, namespaces, deployment operations, certificates, pod exec/logs, port forwarding, readiness, and ordered/parallel dependency setup |
| `praxis/config` | Optional cluster/dependency flags and feature-label suite selection |
| `praxis/gateway` | HTTP client for OpenAI-compatible requests and streaming |
| `praxis/stats` | Chi-square routing-distribution assertions |
| `praxis/sim/recorder` | Standalone recorder backend, in its own Go module |

## Migration from Dockyard

Change `github.com/praxis-proxy/dockyard/funcs` to
`github.com/praxis-proxy/e2e-framework/praxis/funcs`, and likewise for `config`,
`gateway`, and `stats`. Change all `sigs.k8s.io/e2e-framework` imports to
`github.com/praxis-proxy/e2e-framework`.

The runner is excluded. Worker processes, cluster pooling, `WithTests`,
`WithSuiteSetup`, `WithSuiteCleanup`, and runner flags are not provided. The
optional configuration wrapper embeds the ordinary upstream environment; `Run`,
`Setup`, and `Finish` use its lifecycle. Register feature label selectors with
`WithLabelsToSelect`, apply `EnrichLabels` to the environment configuration, and
append `GetSelectedSuiteAdditionalEnvSetup()` to setup after parsing flags.
Suite registration selects features through labels; it does not select Go tests.

The [basic example](examples/basic/main_test.go) demonstrates explicit cluster
creation/destruction and selection. Consumers own their topology and add-on
versions. Build dependency chains after flags have been parsed.

Helm uses the Helm v3 Go SDK and does not require the Helm executable. Upstream's
existing executable-based Helm package is retained separately. Kind/image helpers
still require `kind` and/or Docker. Manifest and API helpers use Go clients.

Server-side apply retains field manager `dockyard`, forced field ownership, and
the existing deployment restart annotation for compatibility with reused
clusters. Parallel dependency steps discard returned context values; keep steps
that exchange context state sequential.

The recorder image default remains `ghcr.io/praxis-proxy/dockyard-recorder:latest`
for compatibility. This fork does not publish that image. Supply an available
pinned image or build [the recorder](sim/recorder/Dockerfile) yourself.

## Validation

From the repository root:

```sh
go build ./...
go vet ./...
go test -race -count=1 -timeout=5m ./praxis/...
go test -tags=e2e ./praxis/examples/basic -count=1 -timeout=10m -v
```

The last command needs Docker and Kind. It verifies manifest/CRD reinstallation
and Helm install followed by upgrade using a local chart. To reuse a cluster:

```sh
go test -tags=e2e ./praxis/examples/basic -count=1 -timeout=10m -v \
  -cluster-name=praxis-dev -destroy-cluster=false
kind export kubeconfig --name praxis-dev --kubeconfig=/tmp/praxis-dev.yaml
go test -tags=e2e ./praxis/examples/basic -count=1 -timeout=10m -v \
  -create-cluster=false -cluster-name=praxis-dev -kubeconfig=/tmp/praxis-dev.yaml
kind delete cluster --name praxis-dev
```

Validate the recorder separately with `go test -race ./...` from
`praxis/sim/recorder`. Upstream examples remain in their separate `examples`
module and use a local replacement for the fork root. The testcontainers example
does likewise. The historical Kubebuilder project under
`examples/controller_tests/testdata` remains an independent fixture pinned to its
original upstream framework and Kubernetes versions.

## GitHub Actions

The [CI template](ci.yml) checks build, vet, tests, example compilation, and fresh
and reused Kind clusters. To enable it, move it to `.github/workflows/praxis.yml`
and push using credentials with permission to update workflows. The initial port
could not activate it because the available GitHub OAuth token lacks the
`workflow` scope.

## Maintaining the fork

Initial upstream baseline: `6208b6e` (upstream main at the time of the port).
Praxis packages were copied from the Dockyard working tree, including its current
helper fixes. Both projects are Apache-2.0 licensed; upstream notices are retained.

Keep additions under `praxis/` where practical. The intentional repository-wide
changes are the module/import path rename and dependency alignment for the Helm
SDK, Kubernetes clients, and matching controller-runtime v0.25.2. Resolve future upstream import additions to the fork
path as part of each update.

Add the upstream remote once:

```sh
git remote add upstream https://github.com/kubernetes-sigs/e2e-framework.git
```

Fetch upstream and merge the desired release or commit on an update branch, run
CI, and merge through a PR. Preserve shared history; do not force-sync the fork.
This initial port does not configure scheduled synchronization or publish a
release. Use distinct fork tags such as `v0.7.0-praxis.1` when releasing.
