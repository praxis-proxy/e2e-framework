//go:build e2e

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

package portforward

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"testing"
	"time"

	"github.com/praxis-proxy/e2e-framework/pkg/env"
	"github.com/praxis-proxy/e2e-framework/pkg/envconf"
	"github.com/praxis-proxy/e2e-framework/pkg/envfuncs"
	"github.com/praxis-proxy/e2e-framework/third_party/kind"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/client-go/kubernetes"
)

var integrationConfig *envconf.Config

func TestMain(m *testing.M) {
	cfg, err := envconf.NewFromFlags()
	if err != nil {
		panic(err)
	}
	integrationConfig = cfg
	name := envconf.RandomName("portforward", 20)
	environment := env.NewWithConfig(cfg)
	environment.Setup(envfuncs.CreateCluster(kind.NewProvider(), name))
	environment.Finish(envfuncs.DestroyCluster(name))
	os.Exit(environment.Run(m))
}

func TestForwardHTTPInKind(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	config := integrationConfig.Client().RESTConfig()
	client, err := kubernetes.NewForConfig(config)
	if err != nil {
		t.Fatal(err)
	}
	ns := envconf.RandomName("portforward", 20)
	if _, err := client.CoreV1().Namespaces().Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: ns}}, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		if err := client.CoreV1().Namespaces().Delete(ctx, ns, metav1.DeleteOptions{}); err != nil {
			t.Error(err)
		}
	})
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "echo", Namespace: ns, Labels: map[string]string{"app": "echo"}},
		Spec: corev1.PodSpec{Containers: []corev1.Container{{
			Name: "http", Image: "busybox:1.37.0",
			Command:        []string{"sh", "-c", "mkdir -p /www && echo hello-portforward > /www/index.html && exec httpd -f -p 8080 -h /www"},
			Ports:          []corev1.ContainerPort{{Name: "http", ContainerPort: 8080}},
			ReadinessProbe: &corev1.Probe{ProbeHandler: corev1.ProbeHandler{TCPSocket: &corev1.TCPSocketAction{Port: intstr.FromInt32(8080)}}, PeriodSeconds: 1},
		}}},
	}
	if _, err := client.CoreV1().Pods(ns).Create(ctx, pod, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	svc := &corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: "echo", Namespace: ns}, Spec: corev1.ServiceSpec{
		Selector: map[string]string{"app": "echo"},
		Ports:    []corev1.ServicePort{{Name: "numeric", Port: 80, TargetPort: intstr.FromInt32(8080)}, {Name: "named", Port: 81, TargetPort: intstr.FromString("http")}},
	}}
	if _, err := client.CoreV1().Services(ns).Create(ctx, svc, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := wait.PollUntilContextTimeout(ctx, time.Second, 2*time.Minute, true, func(ctx context.Context) (bool, error) {
		pod, err := client.CoreV1().Pods(ns).Get(ctx, "echo", metav1.GetOptions{})
		if err != nil {
			return false, err
		}
		return ready(pod), nil
	}); err != nil {
		t.Fatal(err)
	}
	for _, target := range []struct {
		name    string
		service bool
		port    int
	}{{"pod", false, 8080}, {"numeric target", true, 80}, {"named target", true, 81}} {
		t.Run(target.name, func(t *testing.T) {
			forwardCtx, stop := context.WithCancel(ctx)
			defer stop()
			open := Pod
			if target.service {
				open = Service
			}
			c, err := open(forwardCtx, config, ns, "echo", target.port)
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			httpClient := &http.Client{Timeout: 10 * time.Second}
			response, err := httpClient.Get("http://" + c.Addr())
			if err != nil {
				t.Fatal(err)
			}
			body, err := io.ReadAll(response.Body)
			response.Body.Close()
			httpClient.CloseIdleConnections()
			if err != nil || response.StatusCode != http.StatusOK || string(body) != "hello-portforward\n" {
				t.Fatalf("HTTP response: %s, %q, %v", response.Status, body, err)
			}
			if target.service {
				stop()
				if err := c.Wait(); !errors.Is(err, context.Canceled) {
					t.Fatalf("after cancellation: %v", err)
				}
			} else {
				if err := c.Close(); err != nil {
					t.Fatal(err)
				}
				if err := c.Wait(); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}
