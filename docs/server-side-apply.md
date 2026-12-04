# Applying decoded manifests

[decoder.ApplyHandler](../klient/decoder/apply.go) composes with the existing
stream, directory, and URL decoders to create or reconcile Kubernetes resources
with server-side apply.

```go
apply := decoder.ApplyHandler(cfg.Client().Resources(), func(o *metav1.PatchOptions) {
    o.FieldManager = "my-e2e-tests"
})
err := decoder.DecodeEachFile(ctx, os.DirFS("testdata/manifests"), "*.yaml", apply)
```

The handler serializes each object and sends an apply patch through the existing
resource client. It infers the type metadata of registered Go types, supports
unstructured custom resources, and patches a private copy so input objects stay
unchanged when an API response includes server-owned metadata.

Kubernetes requires a field manager. Choose a stable name for the component that
owns these fields. Repeated application reconciles that manager's declared state,
including removal of fields it previously owned and now omits. Other managers'
fields are preserved. Resources missing from a subsequent manifest are not deleted.

An ownership conflict is returned to the caller. To explicitly take ownership,
set the existing patch option:

```go
force := true
apply := decoder.ApplyHandler(r, func(o *metav1.PatchOptions) {
    o.FieldManager = "my-e2e-tests"
    o.Force = &force
})
```

Dry-run also uses the existing options: `o.DryRun = []string{metav1.DryRunAll}`.
Object namespaces are preserved. Set them in manifests or through decoder
mutation callbacks, taking care to leave cluster-scoped resources unnamespaced.

## Compose with existing APIs

`ApplyWithManifestDir` uses the create handler. Use `DecodeEachFile` with
`ApplyHandler` for server-side apply; existing create behavior is unchanged.

Kind filtering can be a handler callback that invokes `apply` only for matching
objects. Include the API group when kinds can have the same name. Decoding stops
when the handler returns an error.

CRD establishment checks can use `wait.For` with `conditions.ResourceMatch` and a
predicate over the CRD's Established condition. Keep that lifecycle check explicit
when installing a CRD before its instances.
