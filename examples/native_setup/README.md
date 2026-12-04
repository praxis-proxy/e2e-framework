# Native setup and HTTPS workload

This example uses ordinary environment and feature APIs to provision an HTTPS
workload without a project-specific framework layer:

1. Create a disposable Kind cluster and a unique namespace.
2. Run two independent setup operations with `envfuncs.Parallel`: install a local
   Helm chart containing the server configuration, and generate a CA/server
   certificate and create its TLS Secret through the resource client.
3. Render a Kustomize workload and server-side apply it twice with an explicit
   field manager.
4. Wait for the Deployment using the existing conditions and wait APIs.
5. Forward Service port 443 to its named Pod port, and make a real HTTPS request
   that verifies the generated CA and IP SAN.
6. Delete the namespace and destroy the cluster.

The TLS endpoint uses `nginx:1.28.0-alpine`, which the cluster must be able to pull.
Only Docker and Kind executables are required locally; Helm, Kustomize, and
certificate generation run in Go. The namespace step runs before the parallel
group because it updates the environment configuration. Parallel callbacks only
read that configuration and do not exchange returned context values.

From the examples module:

```sh
go test -race ./native_setup -count=1 -timeout=10m -v
```

Pass the standard `-kubeconfig=/absolute/path/to/config` flag to use an existing
cluster. The example creates and deletes only its unique namespace in that mode;
it does not destroy the supplied cluster. Normal feature filtering is supported:

```sh
go test ./native_setup -count=1 -timeout=10m -labels=suite=smoke
```

Cluster and suite setup follow the ordinary environment lifecycle even when
filters exclude an assessment. No separate suite registry or runner is needed.

See [main_test.go](main_test.go) for lifecycle and parallel setup, and
[workflow_test.go](workflow_test.go) for rendering, apply, wait, and TLS traffic.
For `imagePullPolicy: Always` with locally built images, add the native
[Kind local registry](../../third_party/kind/registry.md) lifecycle.
