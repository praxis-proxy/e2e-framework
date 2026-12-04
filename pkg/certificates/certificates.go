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

// Package certificates generates certificate authorities and server certificates for tests.
package certificates

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"time"
)

// CA is a test certificate authority. Create one with GenerateCA.
// The PEM data can be used to configure trust stores and persist the CA.
// Modifying the PEM data does not alter the signing identity.
type CA struct {
	cert    *x509.Certificate
	key     *rsa.PrivateKey
	CertPEM []byte
	KeyPEM  []byte
}

// ServerOptions describes the identity and lifetime of a server certificate.
type ServerOptions struct {
	// CommonName sets the subject; hostname verification uses SANs instead.
	CommonName  string
	DNSNames    []string
	IPAddresses []net.IP
	// Validity must be positive. A signed certificate cannot outlive its CA.
	Validity time.Duration
}

// GenerateCA creates a self-signed CA using an RSA-2048 key and PKCS#8 PEM.
// Validity must be positive. The CA can sign server certificates, but not
// intermediate CAs. NotBefore is backdated one minute to tolerate clock skew.
func GenerateCA(commonName string, validity time.Duration) (*CA, error) {
	if validity <= 0 {
		return nil, fmt.Errorf("CA validity must be positive")
	}
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return nil, err
	}
	serial, err := randomSerial()
	if err != nil {
		return nil, err
	}
	now := time.Now()
	tmpl := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: commonName},
		NotBefore:             now.Add(-time.Minute),
		NotAfter:              now.Add(validity),
		IsCA:                  true,
		BasicConstraintsValid: true,
		MaxPathLen:            0,
		MaxPathLenZero:        true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return nil, err
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, err
	}
	keyPEM, err := marshalKey(key)
	if err != nil {
		return nil, err
	}
	return &CA{cert: cert, key: key, CertPEM: pemBlock("CERTIFICATE", der), KeyPEM: keyPEM}, nil
}

// SignServingCert signs a server certificate with DNS/IP SANs using this CA.
// It returns certificate and PKCS#8 RSA private key PEM, capping the certificate's
// lifetime at the CA's expiration. The CA must be initialized and currently valid.
func (ca *CA) SignServingCert(options ServerOptions) (certPEM, keyPEM []byte, err error) {
	if ca == nil || ca.cert == nil || ca.key == nil {
		return nil, nil, fmt.Errorf("CA must be created with GenerateCA")
	}
	now := time.Now()
	if now.Before(ca.cert.NotBefore) || !now.Before(ca.cert.NotAfter) {
		return nil, nil, fmt.Errorf("CA is not currently valid")
	}
	return newLeaf(options, ca.cert, ca.key)
}

// GenerateSelfSignedServingCert mints a self-signed leaf serving certificate (for a
// webhook/metrics endpoint that only needs a cert, not a shared trust root).
func GenerateSelfSignedServingCert(options ServerOptions) (certPEM, keyPEM []byte, err error) {
	return newLeaf(options, nil, nil)
}

// newLeaf creates a serving leaf. If parent/parentKey are nil the cert is
// self-signed; otherwise it is signed by the parent CA.
func newLeaf(options ServerOptions, parent *x509.Certificate, parentKey *rsa.PrivateKey) (certPEM, keyPEM []byte, err error) {
	if options.Validity <= 0 {
		return nil, nil, fmt.Errorf("server certificate validity must be positive")
	}
	if len(options.DNSNames) == 0 && len(options.IPAddresses) == 0 {
		return nil, nil, fmt.Errorf("server certificate needs at least one DNS name or IP address")
	}
	for _, name := range options.DNSNames {
		if name == "" {
			return nil, nil, fmt.Errorf("DNS SAN must not be empty")
		}
	}
	for _, ip := range options.IPAddresses {
		if ip.To16() == nil {
			return nil, nil, fmt.Errorf("invalid IP SAN: %v", ip)
		}
	}
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return nil, nil, err
	}
	serial, err := randomSerial()
	if err != nil {
		return nil, nil, err
	}
	now := time.Now()
	tmpl := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: options.CommonName},
		NotBefore:             now.Add(-time.Minute),
		NotAfter:              now.Add(options.Validity),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		DNSNames:              options.DNSNames,
		IPAddresses:           options.IPAddresses,
	}
	signer, signerKey := tmpl, key
	if parent != nil {
		signer, signerKey = parent, parentKey
		if tmpl.NotAfter.After(parent.NotAfter) {
			tmpl.NotAfter = parent.NotAfter
		}
		if tmpl.NotBefore.Before(parent.NotBefore) {
			tmpl.NotBefore = parent.NotBefore
		}
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, signer, &key.PublicKey, signerKey)
	if err != nil {
		return nil, nil, err
	}
	keyPEM, err = marshalKey(key)
	if err != nil {
		return nil, nil, err
	}
	return pemBlock("CERTIFICATE", der), keyPEM, nil
}

func randomSerial() (*big.Int, error) {
	// X.509 serial numbers must be positive.
	limit := new(big.Int).Lsh(big.NewInt(1), 128)
	limit.Sub(limit, big.NewInt(1))
	serial, err := rand.Int(rand.Reader, limit)
	if err != nil {
		return nil, err
	}
	return serial.Add(serial, big.NewInt(1)), nil
}

func marshalKey(key *rsa.PrivateKey) ([]byte, error) {
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, err
	}
	return pemBlock("PRIVATE KEY", der), nil
}

func pemBlock(typ string, der []byte) []byte {
	return pem.EncodeToMemory(&pem.Block{Type: typ, Bytes: der})
}
