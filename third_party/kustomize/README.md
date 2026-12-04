# Kustomize

`kustomize.Build(dir)` renders a kustomization into YAML using the Kustomize Go
API. Local bases and overlays need no `kustomize` or `kubectl` executable and no
cluster connection. Put namespace, image, and patch transformations in the
kustomization.

```go
rendered, err := kustomize.Build("testdata/overlays/e2e")
if err != nil {
    return err
}
```

Import the package as
`github.com/praxis-proxy/e2e-framework/third_party/kustomize`.

The result is a multi-document YAML stream. Compose it with the existing decoder
to apply resources, choosing field ownership explicitly:

```go
apply := decoder.ApplyHandler(cfg.Client().Resources(), func(o *metav1.PatchOptions) {
    o.FieldManager = "my-e2e-tests"
})
err = decoder.DecodeEach(ctx, bytes.NewReader(rendered), apply)
```

This example additionally uses `bytes`, `klient/decoder`, and
`k8s.io/apimachinery/pkg/apis/meta/v1` (aliased to `metav1`). See
[server-side apply](../../docs/server-side-apply.md) for conflict handling and
patch options. To inspect or transform resources before applying, use
`decoder.DecodeAll` or a custom handler instead.

Build uses Kustomize's default options: normal load restrictions apply and
external plugins and Helm chart inflation are disabled. Remote Git resources
may require Git and network access. Rendering is synchronous; its Go API does
not accept a cancellation context.

## Migration

Replace `funcs.RenderKustomize(dir)` with `kustomize.Build(dir)`. Replace the former
`praxis/funcs.Kustomize(dir)` setup adapter with a normal `env.Func` that renders
and calls `decoder.DecodeEach`, as above. The caller chooses its apply policy.
