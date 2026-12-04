# Local registry for Kind

`kind.NewLocalRegistry` creates a Docker registry that is reachable from both the
host and Kind nodes. Use it when controllers create Pods with
`imagePullPolicy: Always`: loading an image directly into a node does not provide
a registry for its pull requests.

Import `github.com/praxis-proxy/e2e-framework/third_party/kind` or the matching
`support/kind` package. Docker and Kind executables are required.

```go
registry := kind.NewLocalRegistry("e2e-registry", "e2e-registry-network")
if err := registry.Start(ctx); err != nil {
    return err
}

// Create the Kind cluster through its normal provider lifecycle first.
if err := registry.WireCluster(ctx, clusterName); err != nil {
    return err
}

ref := registry.Ref("application:e2e")
if err := registry.Push(ctx, "application:local", ref); err != nil {
    return err
}
// Use ref as the workload's container image, with imagePullPolicy: Always.
```

The host address is `127.0.0.1:<random-port>`. Each node gets a registry namespace
mapping that resolves this same image reference to the registry container on its
Docker network. `HostPort` exposes the allocated port after Start. Push tags an
existing local image and accepts only references belonging to this registry.

Set `Image` before Start to override the default `registry:2.8.3` image. It must
provide the normal unauthenticated HTTP registry API on port 5000. `KindPath`
selects a custom Kind executable; an empty value uses `kind`. Calls on a registry
instance must be serialized, and its configuration fields must stay unchanged
throughout its lifetime.

## Lifecycle and cleanup

Register registry cleanup before calling Start, including for partial failures.
Register cluster cleanup afterward so it runs first. With Go defers or
`t.Cleanup`, reverse registration order gives the required cleanup order:

1. Destroy the wired Kind clusters through their providers.
2. Call `registry.Delete(cleanupCtx)` with a fresh cleanup context.

Delete removes the registry container, its anonymous data volumes, and a network
created by this helper. It preserves pre-existing shared networks and local image
tags. Remove a pushed local tag separately if it was created only for the test.
An owned network still attached to nodes causes an error; destroy the clusters
and retry Delete. Delete is idempotent and can clean up after a failed Start.

Ownership labels distinguish helper-created resources. Start reuses an existing
registry container only if it carries this package's ownership label for the same
registry name. Delete refuses to remove unrelated containers. Unlabeled
containers from the old helper are not adopted automatically.

Start waits up to 30 seconds for the registry API. Repeated Start and WireCluster
calls are supported. These operations do not change the cluster provider's own
creation or destruction behavior.

## Containerd configuration

Wiring handles containerd configuration versions 1, 2, and 3, using the matching
CRI registry plugin section. An existing single absolute registry directory is
preserved. Otherwise the helper enables `/etc/containerd/certs.d`. Multi-directory
paths and unknown configuration versions return an error.

The helper writes a namespace-specific `hosts.toml` to each node. It restarts
containerd only when the main configuration needs to change. TOML parsing
preserves unrelated setting values; rewriting the main configuration may change
formatting and remove comments. Repeated wiring avoids further main-config
writes and restarts. Destroying the disposable cluster removes these node-side
settings; Delete does not restore configuration in a retained cluster.

## Migration and validation

Replace `funcs.NewLocalRegistry` with `kind.NewLocalRegistry`. Start, HostPort,
Ref, Push, and WireCluster retain their roles. Add explicit Delete cleanup.

Unit tests cover configuration conversion and validation:

```sh
go test -race ./third_party/kind
```

The tagged integration tests create their own registry and Kind cluster, push an
image, run a workload with `imagePullPolicy: Always`, and verify cleanup, repeated
wiring, and preservation of shared resources:

```sh
go test -race -tags=e2e ./third_party/kind -timeout=10m -v
```
