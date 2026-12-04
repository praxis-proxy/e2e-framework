# Port-forwarding

`klient/portforward` opens a TCP port on `127.0.0.1`, selecting a free local
port and forwarding it through the Kubernetes API server. It takes the existing
client's REST config and has no dependency on environment or feature lifecycles.

```go
import "github.com/praxis-proxy/e2e-framework/klient/portforward"

connection, err := portforward.Service(ctx, cfg.Client().RESTConfig(), "default", "gateway", 80)
if err != nil {
    t.Fatal(err)
}
t.Cleanup(func() { _ = connection.Close() })

response, err := http.Get("http://" + connection.Addr())
// Handle err, inspect response, and close response.Body.
```

Use `portforward.Pod(ctx, restConfig, namespace, podName, containerPort)` to
connect directly to a Pod. Both functions return once the local listener is
ready. The Pod must already be running. For Services, the helper selects a
running, ready Pod that is not being deleted. Use the existing resource/wait APIs
to wait for workloads before opening a forward.

The Service port argument is the numeric **Service port**, not its Pod port.
For `port: 80, targetPort: 8080`, pass `80`. Named `targetPort` values are resolved
against the selected Pod's TCP container ports, including restartable sidecars.
Services without selectors and non-TCP ports are unsupported.

Canceling the supplied context closes both the listener and transport. Keep the
context alive while using the connection. `Close` waits for shutdown and is safe
to call repeatedly or concurrently. `Wait` blocks until forwarding stops and
returns the context error, a transport error, or nil after an explicit `Close`.
It does not report errors from individual forwarded TCP connections. A forward
stays attached to its selected Pod; it does not reconnect when that Pod changes.

`LocalPort` exposes the allocated port when a numeric value is needed. The
transport uses Kubernetes' SPDY upgrade protocol and requires permission to
create `pods/portforward`; Service resolution also needs `get services` and
`list pods` in the specified namespace.

The former `praxis/funcs.PortForwardService` helper has been removed. Migrate to
`portforward.Service`, replace `.Local` with `.LocalPort()`, and build URLs using
`"http://" + connection.Addr()`.

Run the unit and transport tests with:

```sh
go test -race ./klient/portforward
```

The integration test provisions its own Kind cluster and exercises real HTTP
traffic through a Pod, a numeric Service target, and a named Service target:

```sh
go test -race -tags=e2e ./klient/portforward -timeout=10m
```
