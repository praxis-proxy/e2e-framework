package funcs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/praxis-proxy/e2e-framework/klient"
	"github.com/praxis-proxy/e2e-framework/pkg/envconf"
	"k8s.io/client-go/rest"
)

// Exercise the real decoder and HTTP client. This server checks apply requests;
// Kubernetes itself remains responsible for validating CRD schemas and SSA merging.
func TestDirectoryApplyCanBeRepeated(t *testing.T) {
	for _, kind := range []string{"ConfigMap", "CustomResourceDefinition"} {
		t.Run(kind, func(t *testing.T) {
			groupVersion, plural, name := "v1", "configmaps", "fixture"
			if kind == "CustomResourceDefinition" {
				groupVersion, plural, name = "apiextensions.k8s.io/v1", "customresourcedefinitions", "widgets.example.com"
			}
			var mu sync.Mutex
			patches, gets := 0, 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Path {
				case "/api":
					fmt.Fprint(w, `{"kind":"APIVersions","apiVersion":"v1","versions":["v1"]}`)
				case "/apis":
					fmt.Fprint(w, `{"kind":"APIGroupList","apiVersion":"v1","groups":[{"name":"apiextensions.k8s.io","versions":[{"groupVersion":"apiextensions.k8s.io/v1","version":"v1"}],"preferredVersion":{"groupVersion":"apiextensions.k8s.io/v1","version":"v1"}}]}`)
				case "/api/v1", "/apis/apiextensions.k8s.io/v1":
					fmt.Fprintf(w, `{"kind":"APIResourceList","apiVersion":"v1","groupVersion":%q,"resources":[{"name":%q,"kind":%q,"namespaced":%t,"verbs":["get","patch"]}]}`, groupVersion, plural, kind, kind == "ConfigMap")
				default:
					if !strings.HasSuffix(r.URL.Path, "/"+plural+"/"+name) {
						t.Errorf("unexpected request (must not list unrelated CRDs): %s %s", r.Method, r.URL.Path)
						http.NotFound(w, r)
						return
					}
					switch r.Method {
					case http.MethodPatch:
						if r.Header.Get("Content-Type") != "application/apply-patch+yaml" || r.URL.Query().Get("fieldManager") != "dockyard" {
							t.Errorf("expected server-side apply, got headers=%v query=%s", r.Header, r.URL.RawQuery)
						}
						var body map[string]any
						if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
							t.Errorf("decode apply body: %v", err)
						}
						if body["kind"] != kind || body["apiVersion"] != groupVersion {
							t.Errorf("missing type metadata in apply: %v", body)
						}
						mu.Lock()
						patches++
						mu.Unlock()
					case http.MethodGet:
						mu.Lock()
						gets++
						mu.Unlock()
					default:
						t.Errorf("unexpected method: %s", r.Method)
						w.WriteHeader(http.StatusMethodNotAllowed)
						return
					}
					fmt.Fprintf(w, `{"apiVersion":%q,"kind":%q,"metadata":{"name":%q},"status":{"conditions":[{"type":"Established","status":"True"}]}}`, groupVersion, kind, name)
				}
			}))
			defer server.Close()
			client, err := klient.New(&rest.Config{Host: server.URL})
			if err != nil {
				t.Fatal(err)
			}
			cfg := envconf.New().WithClient(client)
			dir := t.TempDir()
			manifest := fmt.Sprintf("apiVersion: %s\nkind: %s\nmetadata:\n  name: %s\n", groupVersion, kind, name)
			if err := os.WriteFile(filepath.Join(dir, "fixture.yaml"), []byte(manifest), 0600); err != nil {
				t.Fatal(err)
			}
			for range 2 {
				if kind == "CustomResourceDefinition" {
					_, err = InstallCRDs(dir)(t.Context(), cfg)
				} else {
					_, err = ApplyManifests(dir, "*.yaml")(t.Context(), cfg)
					if err == nil {
						ApplyResources(dir, "*.yaml")(t.Context(), t, cfg)
					}
				}
				if err != nil {
					t.Fatal(err)
				}
			}
			mu.Lock()
			defer mu.Unlock()
			if kind == "CustomResourceDefinition" {
				if patches != 2 || gets != 2 {
					t.Fatalf("patches=%d gets=%d, want 2 of each", patches, gets)
				}
			} else if patches != 4 {
				t.Fatalf("patches=%d, want 4", patches)
			}
		})
	}
}

func TestDeploymentWaitHonorsCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	// A cancelled wait must return without trying to connect to Kubernetes.
	client, err := klient.New(&rest.Config{Host: "http://127.0.0.1:1"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = WaitForDeploymentAvailable("default", "missing", time.Second)(ctx, envconf.New().WithClient(client))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context cancellation, got %v", err)
	}
}
