/*
Copyright 2026 The Kubernetes Authors.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package certificates_test

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/praxis-proxy/e2e-framework/pkg/certificates"
)

func TestTLSRoundTrip(t *testing.T) {
	for _, selfSigned := range []bool{false, true} {
		name := "CA signed"
		if selfSigned {
			name = "self signed"
		}
		t.Run(name, func(t *testing.T) {
			options := certificates.ServerOptions{DNSNames: []string{"localhost"}, IPAddresses: []net.IP{net.ParseIP("127.0.0.1"), net.ParseIP("::1")}, Validity: time.Hour}
			var certPEM, keyPEM, rootPEM []byte
			var err error
			if selfSigned {
				certPEM, keyPEM, err = certificates.GenerateSelfSignedServingCert(options)
				rootPEM = certPEM
			} else {
				ca, caErr := certificates.GenerateCA("test-ca", time.Hour)
				if caErr != nil {
					t.Fatal(caErr)
				}
				// Check that the exported CA certificate and PKCS#8 private key match.
				if _, err := tls.X509KeyPair(ca.CertPEM, ca.KeyPEM); err != nil {
					t.Fatal(err)
				}
				certPEM, keyPEM, err = ca.SignServingCert(options)
				rootPEM = ca.CertPEM
			}
			if err != nil {
				t.Fatal(err)
			}
			leaf := parseLeaf(t, certPEM)
			for _, host := range []string{"localhost", "127.0.0.1", "::1"} {
				if err := leaf.VerifyHostname(host); err != nil {
					t.Fatal(err)
				}
			}
			keyPair, err := tls.X509KeyPair(certPEM, keyPEM)
			if err != nil {
				t.Fatal(err)
			}
			server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "secure") }))
			server.TLS = &tls.Config{Certificates: []tls.Certificate{keyPair}}
			server.StartTLS()
			defer server.Close()
			roots := x509.NewCertPool()
			if !roots.AppendCertsFromPEM(rootPEM) {
				t.Fatal("invalid trust root")
			}
			transport := &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots}}
			defer transport.CloseIdleConnections()
			client := &http.Client{Transport: transport, Timeout: 5 * time.Second}
			response, err := client.Get(server.URL)
			if err != nil {
				t.Fatal(err)
			}
			defer response.Body.Close()
			body, err := io.ReadAll(response.Body)
			if err != nil || string(body) != "secure" {
				t.Fatalf("got %q, %v", body, err)
			}
		})
	}
}

func TestSignedCertificateCannotOutliveCA(t *testing.T) {
	ca, err := certificates.GenerateCA("short-lived", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	certPEM, _, err := ca.SignServingCert(certificates.ServerOptions{DNSNames: []string{"example.test"}, Validity: 24 * time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	if !parseLeaf(t, certPEM).NotAfter.Equal(parseLeaf(t, ca.CertPEM).NotAfter) {
		t.Fatal("server certificate expiration was not capped at CA expiration")
	}
}

func TestInvalidOptions(t *testing.T) {
	for _, validity := range []time.Duration{0, -time.Hour} {
		if _, err := certificates.GenerateCA("test", validity); err == nil {
			t.Fatal("invalid CA validity accepted")
		}
	}
	for _, options := range []certificates.ServerOptions{
		{DNSNames: []string{"example.test"}},
		{DNSNames: []string{"example.test"}, Validity: -time.Hour},
		{CommonName: "example.test", Validity: time.Hour},
		{DNSNames: []string{""}, Validity: time.Hour},
		{IPAddresses: []net.IP{nil}, Validity: time.Hour},
	} {
		if _, _, err := certificates.GenerateSelfSignedServingCert(options); err == nil {
			t.Fatalf("invalid options accepted: %+v", options)
		}
	}
	for _, ca := range []*certificates.CA{nil, {}} {
		if _, _, err := ca.SignServingCert(certificates.ServerOptions{DNSNames: []string{"example.test"}, Validity: time.Hour}); err == nil {
			t.Fatal("uninitialized CA accepted")
		}
	}
}

func parseLeaf(t *testing.T, certPEM []byte) *x509.Certificate {
	t.Helper()
	block, _ := pem.Decode(certPEM)
	if block == nil {
		t.Fatal("no PEM block in cert")
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		t.Fatalf("parse cert: %v", err)
	}
	return cert
}

func TestGenerateCA(t *testing.T) {
	ca, err := certificates.GenerateCA("test-ca", 48*time.Hour)
	if err != nil {
		t.Fatalf("GenerateCA: %v", err)
	}
	cert := parseLeaf(t, ca.CertPEM)
	if !cert.IsCA {
		t.Error("CA cert IsCA = false, want true")
	}
	if cert.KeyUsage&x509.KeyUsageCertSign == 0 {
		t.Error("CA cert missing KeyUsageCertSign")
	}
	if cert.Subject.CommonName != "test-ca" {
		t.Errorf("CA CN = %q", cert.Subject.CommonName)
	}
	if parseLeaf(t, ca.CertPEM) == nil || len(ca.KeyPEM) == 0 {
		t.Error("CA PEM encodings missing")
	}
}

func TestSignServingCertVerifiesAgainstCA(t *testing.T) {
	ca, err := certificates.GenerateCA("test-ca", 48*time.Hour)
	if err != nil {
		t.Fatalf("GenerateCA: %v", err)
	}
	sans := []string{"example-api", "example-api.example-system", "example-api.example-system.svc", "example-api.example-system.svc.cluster.local"}
	certPEM, keyPEM, err := ca.SignServingCert(certificates.ServerOptions{CommonName: "example-api.example-system.svc", DNSNames: sans, Validity: 48 * time.Hour})
	if err != nil {
		t.Fatalf("SignServingCert: %v", err)
	}
	if len(keyPEM) == 0 {
		t.Fatal("empty key PEM")
	}
	leaf := parseLeaf(t, certPEM)
	if leaf.IsCA {
		t.Error("serving cert must not be a CA")
	}

	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(ca.CertPEM) {
		t.Fatal("failed to add CA to pool")
	}
	for _, dns := range []string{"example-api.example-system.svc", "example-api.example-system.svc.cluster.local"} {
		if _, err := leaf.Verify(x509.VerifyOptions{
			Roots:     roots,
			DNSName:   dns,
			KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		}); err != nil {
			t.Errorf("verify %s against CA: %v", dns, err)
		}
	}
	// A SAN not on the cert must fail.
	if _, err := leaf.Verify(x509.VerifyOptions{Roots: roots, DNSName: "other.example.com"}); err == nil {
		t.Error("verify of unlisted DNS name unexpectedly succeeded")
	}
}

func TestSelfSignedServingCertHasSAN(t *testing.T) {
	certPEM, _, err := certificates.GenerateSelfSignedServingCert(certificates.ServerOptions{
		CommonName: "webhook.example.svc",
		DNSNames:   []string{"webhook", "webhook.example.svc"},
		Validity:   48 * time.Hour,
	})
	if err != nil {
		t.Fatalf("GenerateSelfSignedServingCert: %v", err)
	}
	leaf := parseLeaf(t, certPEM)
	if got := leaf.DNSNames; len(got) != 2 {
		t.Errorf("DNSNames = %v, want 2", got)
	}
	if len(leaf.ExtKeyUsage) == 0 || leaf.ExtKeyUsage[0] != x509.ExtKeyUsageServerAuth {
		t.Error("missing serverAuth ext key usage")
	}
}
