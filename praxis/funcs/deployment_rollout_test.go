package funcs

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/praxis-proxy/e2e-framework/klient"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/rest"
)

func TestDeploymentScaleDownWaitsForPodDeletion(t *testing.T) {
	for _, terminating := range []bool{true, false} {
		name := "pods deleted"
		if terminating {
			name = "terminating pod remains despite zero replicas"
		}
		t.Run(name, func(t *testing.T) {
			zero := int32(0)
			dep := appsv1.Deployment{
				TypeMeta:   metav1.TypeMeta{APIVersion: "apps/v1", Kind: "Deployment"},
				ObjectMeta: metav1.ObjectMeta{Name: "gateway", Namespace: "default", Generation: 2},
				Spec: appsv1.DeploymentSpec{
					Replicas: &zero,
					Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "gateway"}},
				},
				Status: appsv1.DeploymentStatus{ObservedGeneration: 2},
			}
			pods := corev1.PodList{TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "PodList"}}
			if terminating {
				now := metav1.Now()
				pods.Items = []corev1.Pod{{ObjectMeta: metav1.ObjectMeta{
					Name: "old-gateway", Namespace: "default", DeletionTimestamp: &now,
					Labels: map[string]string{"app": "gateway"},
				}}}
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				var response any
				switch r.URL.Path {
				case "/api":
					response = metav1.APIVersions{Versions: []string{"v1"}}
				case "/apis":
					response = metav1.APIGroupList{Groups: []metav1.APIGroup{{
						Name: "apps", Versions: []metav1.GroupVersionForDiscovery{{GroupVersion: "apps/v1", Version: "v1"}},
					}}}
				case "/api/v1":
					response = metav1.APIResourceList{GroupVersion: "v1", APIResources: []metav1.APIResource{{Name: "pods", Kind: "Pod", Namespaced: true}}}
				case "/apis/apps/v1":
					response = metav1.APIResourceList{GroupVersion: "apps/v1", APIResources: []metav1.APIResource{{Name: "deployments", Kind: "Deployment", Namespaced: true}}}
				case "/apis/apps/v1/namespaces/default/deployments/gateway":
					response = dep
				case "/api/v1/namespaces/default/pods":
					if got := r.URL.Query().Get("labelSelector"); got != "app=gateway" {
						t.Errorf("pod selector = %q, want app=gateway", got)
					}
					response = pods
				default:
					t.Errorf("unexpected API request: %s", r.URL)
					http.NotFound(w, r)
					return
				}
				if err := json.NewEncoder(w).Encode(response); err != nil {
					t.Errorf("encode API response: %v", err)
				}
			}))
			defer server.Close()
			client, err := klient.New(&rest.Config{Host: server.URL})
			if err != nil {
				t.Fatal(err)
			}
			err = WaitDeploymentRollout(context.Background(), client, "default", "gateway", 200*time.Millisecond)
			if terminating && err == nil {
				t.Fatal("scale-down completed while the old pod was still terminating")
			}
			if !terminating && err != nil {
				t.Fatalf("scale-down with no remaining pods: %v", err)
			}
		})
	}
}
