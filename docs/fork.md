# Fork additions and migration

This fork adds reusable facilities directly to the existing e2e-framework package
layout. Consumers use `github.com/praxis-proxy/e2e-framework` consistently for all
framework imports. Mixing fork and upstream import paths produces distinct Go
types. No consumer `replace` directive is needed for a published fork version.

```sh
go get github.com/praxis-proxy/e2e-framework@main
```

Commit the resolved module version and checksums. Prefer a tagged fork release
when available. The [native setup example](../examples/native_setup) shows the
facilities working together with the existing lifecycle and resource APIs.

## Generic additions

| Package | Addition |
| --- | --- |
| [third_party/helm](../third_party/helm/README.md) | Helm v3 SDK install, upgrade, render, test, and uninstall; replaces the executable manager |
| [pkg/envfuncs](parallel-setup.md) | Parallel environment stages; Helm release setup through `envfuncs.Helm` |
| [klient/decoder](server-side-apply.md) | `ApplyHandler` composes existing decoders with server-side apply |
| [klient/portforward](port-forwarding.md) | Pod and Service TCP forwarding with explicit lifetime and target-port resolution |
| [third_party/kustomize](../third_party/kustomize/README.md) | In-process rendering to YAML, separate from apply policy |
| [pkg/certificates](../pkg/certificates/README.md) | Test CA and server certificates with DNS/IP SANs |
| [third_party/kind](../third_party/kind/registry.md) | Local registry provisioning, push, node wiring, and cleanup; also exposed through `support/kind` |

## Removal of the initial Praxis layer

The initial Dockyard port under `praxis/` has been removed after extracting these
generic additions. The original Dockyard repository is unchanged. The AI Gateway
client, recorder, routing statistics, add-on installers, OpenShift service-CA
integration, and custom suite/environment wrapper remain consumer concerns;
their original implementations remain in
[Dockyard](https://github.com/praxis-proxy/dockyard).

Replace old wrapper usage with the existing framework operations:

| Former helper | Composition to use |
| --- | --- |
| `NewDeps`, `EnvFuncs`, dependency `With*` chains | `environment.Setup(stepA, stepB, ...)`, with `envfuncs.Parallel` for independent stages |
| Custom suite registry and labels | Native feature labels and filtering flags; consumer-owned conditional setup |
| Manifest/CRD installation wrappers | Existing decoders with `ApplyHandler`; explicitly wait for CRD establishment before applying instances |
| Namespace, Secret, ConfigMap creation | `envfuncs.CreateNamespace` or typed objects through the resource client |
| Apply-by-kind wrappers | A decoder handler that selects API groups/kinds before invoking apply |
| Phase, annotation, and availability waits | Existing `conditions.ResourceMatch` and `wait.For` |
| Annotation and restart wrappers | Existing `Resources.Patch` with a caller-owned patch |
| Deployment pod/exec/log wrappers | Existing resource Get/List, `ExecInDeployment`, or client-go's Pod logs API |
| Image loading | Existing `envfuncs.LoadImageToCluster` provider support |
| Docker build/pull/tag and script wrappers | Consumer-owned commands with context cancellation, or the consumer's build tooling |
| Add-on installation helpers | Explicit consumer setup using a pinned chart or manifests and the generic Helm/decoder APIs |
| Per-feature Create/Delete/AllOf adapters | Feature Setup/Teardown callbacks invoking the existing resource APIs |

The previous wrappers' implicit force-apply policy and `dockyard` field manager
are not generic defaults. Callers now choose field ownership, namespace policy,
and whether conflicts should be forced. Cleanup errors should be handled
explicitly rather than discarded by best-effort wrappers.

## Verification

From the repository root:

```sh
go build ./...
go vet ./...
go test -exec /bin/true ./...
go test -race ./third_party/helm ./third_party/kustomize ./third_party/kind ./klient/portforward ./pkg/certificates
```

The `-exec /bin/true` command compiles all root-module tests without executing
their cluster setup. Live tests require Docker and Kind:

```sh
go test -race -tags=e2e ./third_party/helm ./third_party/kind ./klient/portforward -timeout=10m
go test -race ./klient/decoder -run '^TestApplyHandler' -timeout=5m
go test -race ./pkg/envfuncs -run '^TestParallel' -timeout=5m
cd examples
go test -exec /bin/true ./...
go test -race ./native_setup -timeout=10m
```

The [fork CI template](../hack/fork-ci.yml) contains these checks and example
compilation. It is not an active workflow. To activate it, place it under
`.github/workflows/` and push with credentials allowed to update workflows; the
credentials used for the initial port lacked that permission.

## Maintaining upstream history

The initial port's upstream baseline was `6208b6e`. Keep the fork's shared Git
history. Fetch upstream changes onto an update branch, merge the selected release
or commit, resolve new upstream imports to the fork's module path, run the checks,
and review the update through a pull request:

```sh
git remote add upstream https://github.com/kubernetes-sigs/e2e-framework.git
git fetch upstream
git switch -c update-upstream
git merge upstream/main
```

Add the remote only once. Avoid force-syncing the fork: that would discard its
additions. Keep related changes independently reviewable for future upstream
contributions, and publish distinct fork version tags. This cleanup does not
configure scheduled synchronization or publish a release.
