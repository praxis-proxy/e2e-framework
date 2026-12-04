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

package native_setup_test

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/praxis-proxy/e2e-framework/klient/decoder"
	"github.com/praxis-proxy/e2e-framework/klient/portforward"
	"github.com/praxis-proxy/e2e-framework/klient/wait"
	"github.com/praxis-proxy/e2e-framework/klient/wait/conditions"
	"github.com/praxis-proxy/e2e-framework/pkg/envconf"
	"github.com/praxis-proxy/e2e-framework/pkg/features"
	"github.com/praxis-proxy/e2e-framework/third_party/kustomize"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestHTTPSWorkload(t *testing.T) {
	feature := features.New("HTTPS workload using native setup helpers").
		WithLabel("suite", "smoke").
		Setup(func(ctx context.Context, t *testing.T, cfg *envconf.Config) context.Context {
			rendered, err := kustomize.Build("testdata/workload")
			if err != nil {
				t.Fatal(err)
			}
			apply := decoder.ApplyHandler(cfg.Client().Resources(), func(o *metav1.PatchOptions) { o.FieldManager = "native-setup-example" })
			// This fixture contains only namespaced Deployments and Services.
			for range 2 {
				if err := decoder.DecodeEach(ctx, bytes.NewReader(rendered), apply, decoder.MutateNamespace(cfg.Namespace())); err != nil {
					t.Fatal(err)
				}
			}
			if err := wait.For(conditions.New(cfg.Client().Resources()).DeploymentAvailable("sample-server", cfg.Namespace()),
				wait.WithContext(ctx), wait.WithTimeout(3*time.Minute)); err != nil {
				t.Fatal(err)
			}
			return ctx
		}).
		Assess("Service port maps to the TLS endpoint", func(ctx context.Context, t *testing.T, cfg *envconf.Config) context.Context {
			forwardCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
			defer cancel()
			connection, err := portforward.Service(forwardCtx, cfg.Client().RESTConfig(), cfg.Namespace(), "sample-server", 443)
			if err != nil {
				t.Fatal(err)
			}
			defer connection.Close()
			roots := x509.NewCertPool()
			if !roots.AppendCertsFromPEM(ca.CertPEM) {
				t.Fatal("invalid CA bundle")
			}
			transport := &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots}}
			defer transport.CloseIdleConnections()
			client := &http.Client{Transport: transport, Timeout: 10 * time.Second}
			request, err := http.NewRequestWithContext(forwardCtx, http.MethodGet, "https://"+connection.Addr(), nil)
			if err != nil {
				t.Fatal(err)
			}
			response, err := client.Do(request)
			if err != nil {
				t.Fatal(err)
			}
			defer response.Body.Close()
			body, err := io.ReadAll(response.Body)
			if err != nil {
				t.Fatal(err)
			}
			if response.StatusCode != http.StatusOK || string(body) != "hello from e2e-framework\n" {
				t.Fatalf("unexpected response: %s %q", response.Status, body)
			}
			return ctx
		}).Feature()
	environment.Test(t, feature)
}
