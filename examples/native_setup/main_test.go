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
	"context"
	"net"
	"os"
	"testing"
	"time"

	"github.com/praxis-proxy/e2e-framework/pkg/certificates"
	"github.com/praxis-proxy/e2e-framework/pkg/env"
	"github.com/praxis-proxy/e2e-framework/pkg/envconf"
	"github.com/praxis-proxy/e2e-framework/pkg/envfuncs"
	"github.com/praxis-proxy/e2e-framework/support/kind"
	"github.com/praxis-proxy/e2e-framework/third_party/helm"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

var environment env.Environment
var ca *certificates.CA

func TestMain(m *testing.M) {
	cfg, err := envconf.NewFromFlags()
	if err != nil {
		panic(err)
	}
	environment = env.NewWithConfig(cfg)
	// An explicit standard -kubeconfig selects an existing cluster. Otherwise
	// this example provisions and destroys its own disposable Kind cluster.
	var setup, finish []env.Func
	if cfg.KubeconfigFile() == "" {
		cluster := envconf.RandomName("native-setup", 20)
		setup = append(setup, envfuncs.CreateCluster(kind.NewProvider(), cluster))
		finish = append(finish, envfuncs.DestroyCluster(cluster))
	}
	namespace := envconf.RandomName("native-setup", 20)
	setup = append(setup,
		envfuncs.CreateNamespace(namespace),
		// These steps only read cfg. They do not exchange returned context values.
		envfuncs.Parallel(
			envfuncs.Helm(helm.Chart{Release: "fixture", Chart: "testdata/chart", Namespace: namespace}),
			createServingCertificate,
		),
	)
	environment.Setup(setup...)
	environment.Finish(append([]env.Func{envfuncs.DeleteNamespace(namespace)}, finish...)...)
	os.Exit(environment.Run(m))
}

func createServingCertificate(ctx context.Context, cfg *envconf.Config) (context.Context, error) {
	authority, err := certificates.GenerateCA("example-ca", time.Hour)
	if err != nil {
		return ctx, err
	}
	certPEM, keyPEM, err := authority.SignServingCert(certificates.ServerOptions{
		DNSNames: []string{"localhost"}, IPAddresses: []net.IP{net.ParseIP("127.0.0.1")}, Validity: time.Hour,
	})
	if err != nil {
		return ctx, err
	}
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "server-tls", Namespace: cfg.Namespace()}, Type: corev1.SecretTypeTLS,
		Data: map[string][]byte{corev1.TLSCertKey: certPEM, corev1.TLSPrivateKeyKey: keyPEM},
	}
	if err := cfg.Client().Resources().Create(ctx, secret); err != nil {
		return ctx, err
	}
	// The test reads this only after Parallel has joined both setup callbacks.
	ca = authority
	return ctx, nil
}
