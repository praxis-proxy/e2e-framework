# Parallel environment setup

`envfuncs.Parallel` groups independent environment functions into one concurrent
stage. The normal environment lifecycle still runs stages in order:

```go
environment.Setup(
    createCluster,
    envfuncs.Parallel(loadImageA, loadImageB),
    installApplication,
)
```

Import `github.com/praxis-proxy/e2e-framework/pkg/envfuncs`. Each callback has the
ordinary `env.Func` signature. Application installation begins only after both
image loads finish successfully. Existing `Setup` calls handle sequencing, so no
dependency builder is needed for this pattern.

The first callback error cancels the shared child context. The stage waits for
all callbacks to finish, including their cleanup, then returns that error.
Callbacks must observe cancellation themselves. If no callback fails, parent
cancellation is still returned as an error. An already canceled parent prevents
execution, and nil callbacks are skipped.

The original parent context is always returned. Contexts returned by callbacks
are discarded, including for groups with one callback. The child context is
canceled when the group finishes; do not retain it for background services that
must survive setup. Keep steps that exchange context values sequential.

Callbacks receive the same configuration pointer. They must coordinate mutations
of shared state themselves. In particular, changing the environment namespace or
calling `WithNamespace` on a shared resource client concurrently is unsafe. Group
only independent, concurrency-safe operations.

## Migration

Replace `praxis/funcs.Parallel` with `envfuncs.Parallel`, and dependency-builder
chains with ordinary `environment.Setup` stages. The old single-callback
special case that propagated its returned context has been removed; use an
ordinary sequential setup step when that context must be retained.
