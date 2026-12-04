# Test certificates

`pkg/certificates` generates test CAs and server certificates using Go's standard
library. It has no Kubernetes dependency and requires no OpenSSL executable.

```go
ca, err := certificates.GenerateCA("e2e-ca", 24*time.Hour)
if err != nil {
    return err
}
certPEM, keyPEM, err := ca.SignServingCert(certificates.ServerOptions{
    CommonName:  "webhook",
    DNSNames:    []string{"webhook", "webhook.default.svc"},
    IPAddresses: []net.IP{net.ParseIP("127.0.0.1"), net.ParseIP("::1")},
    Validity:    time.Hour,
})
if err != nil {
    return err
}
```

Import `github.com/praxis-proxy/e2e-framework/pkg/certificates`, `net`, and `time`
for this example. The returned bytes contain certificate and PKCS#8 private-key
PEM, ready for `tls.X509KeyPair` or the `tls.crt`/`tls.key` fields of a Kubernetes
TLS Secret. Create that Secret using the existing resource APIs. The CA's
`CertPEM` can populate a trust pool or CA bundle; `KeyPEM` contains its private key.

For a self-signed server certificate, call
`certificates.GenerateSelfSignedServingCert` with the same `ServerOptions`.
Trust that certificate explicitly in the client. Certificates support server
authentication and use RSA-2048 keys. This API does not issue client certificates
or intermediate CAs.

Validity must be positive, and server certificates require at least one DNS or
IP SAN. CommonName sets the subject; it does not replace SANs for hostname
verification. NotBefore is backdated one minute to tolerate clock skew; NotAfter
is calculated from the requested validity without subtracting that minute.
Signed certificates' validity is bounded by the CA's validity. Signing requires
an initialized, currently valid CA.

## Migration

Certificate generation has moved from `praxis/funcs` into this package.
`GenerateCA` keeps its arguments. `SignServingCert` and
`GenerateSelfSignedServingCert` now take `ServerOptions`, which adds IP SANs.
The CA's parsed certificate and key are private; use its PEM fields for export
or parse them with `crypto/x509` when inspection is needed.

The OpenShift service-CA annotation helper is consumer-owned; its original
implementation remains in Dockyard. Secret creation and annotation-based
reconciliation are separate from certificate generation. The framework's former
`praxis` package has been removed.
