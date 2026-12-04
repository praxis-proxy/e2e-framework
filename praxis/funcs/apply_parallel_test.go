package funcs

import (
	"sync"
	"testing"

	"github.com/praxis-proxy/e2e-framework/klient"
	"github.com/praxis-proxy/e2e-framework/pkg/envconf"
	corev1 "k8s.io/api/core/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
)

// Reproduce a live client's scheme reads overlapping manifest-client creation.
// Under -race this catches registration that only locks other writers.
func TestNewResourcesAlongsideTypedClients(t *testing.T) {
	client, err := klient.New(&rest.Config{Host: "https://127.0.0.1:1"})
	if err != nil {
		t.Fatal(err)
	}
	cfg := envconf.New().WithClient(client)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(writer bool) {
			defer wg.Done()
			<-start
			for j := 0; j < 50; j++ {
				if writer {
					if _, err := newResources(cfg); err != nil {
						t.Error(err)
						return
					}
				} else {
					for _, obj := range []runtime.Object{&corev1.ConfigMap{}, &apiextensionsv1.CustomResourceDefinition{}} {
						if _, _, err := clientgoscheme.Scheme.ObjectKinds(obj); err != nil {
							t.Error(err)
						}
					}
				}
			}
		}(i == 0)
	}
	close(start)
	wg.Wait()
}
