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
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/httpstream"
	streamspdy "k8s.io/apimachinery/pkg/util/httpstream/spdy"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/client-go/rest"
	clientforward "k8s.io/client-go/tools/portforward"
)

func TestTargetPort(t *testing.T) {
	always := corev1.ContainerRestartPolicyAlways
	pod := &corev1.Pod{Spec: corev1.PodSpec{
		Containers:     []corev1.Container{{Ports: []corev1.ContainerPort{{Name: "http", ContainerPort: 8080, Protocol: corev1.ProtocolTCP}, {Name: "udp", ContainerPort: 5353, Protocol: corev1.ProtocolUDP}}}},
		InitContainers: []corev1.Container{{RestartPolicy: &always, Ports: []corev1.ContainerPort{{Name: "sidecar", ContainerPort: 9090}}}, {Ports: []corev1.ContainerPort{{Name: "init", ContainerPort: 1234}}}},
	}}
	for _, tc := range []struct {
		name   string
		target intstr.IntOrString
		want   int
	}{
		{"numeric", intstr.FromInt32(8081), 8081},
		{"default", intstr.FromInt32(0), 80},
		{"named", intstr.FromString("http"), 8080},
		{"sidecar", intstr.FromString("sidecar"), 9090},
		{"missing", intstr.FromString("missing"), 0},
		{"udp", intstr.FromString("udp"), 0},
		{"ordinary init", intstr.FromString("init"), 0},
		{"invalid", intstr.FromInt32(65536), 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := targetPort(pod, corev1.ServicePort{Port: 80, TargetPort: tc.target})
			if tc.want == 0 {
				if err == nil {
					t.Fatal("expected resolution error")
				}
				return
			}
			if err != nil || got != tc.want {
				t.Fatalf("got %d, %v; want %d", got, err, tc.want)
			}
		})
	}
}

func TestServiceRequiresTCPPort(t *testing.T) {
	svc := &corev1.Service{Spec: corev1.ServiceSpec{Ports: []corev1.ServicePort{{Port: 53, Protocol: corev1.ProtocolUDP}, {Port: 80, Protocol: corev1.ProtocolTCP}}}}
	for _, port := range []int{53, 81} {
		if _, err := findServicePort(svc, port); err == nil {
			t.Fatalf("accepted port %d", port)
		}
	}
	if _, err := findServicePort(svc, 80); err != nil {
		t.Fatal(err)
	}
}

func TestPodReadiness(t *testing.T) {
	pod := &corev1.Pod{Status: corev1.PodStatus{Phase: corev1.PodRunning, Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}}}}
	if !ready(pod) {
		t.Fatal("ready running Pod rejected")
	}
	pod.DeletionTimestamp = &metav1.Time{Time: time.Now()}
	if ready(pod) {
		t.Fatal("deleting Pod accepted")
	}
	pod.DeletionTimestamp = nil
	pod.Status.Phase = corev1.PodSucceeded
	if ready(pod) {
		t.Fatal("completed Pod accepted")
	}
	pod.Status.Phase = corev1.PodRunning
	pod.Status.Conditions[0].Status = corev1.ConditionFalse
	if ready(pod) {
		t.Fatal("unready Pod accepted")
	}
}

func TestValidation(t *testing.T) {
	for _, open := range []func(context.Context, *rest.Config, string, string, int) (*Connection, error){Pod, Service} {
		for _, tc := range []struct {
			config   *rest.Config
			ns, name string
			port     int
		}{
			{nil, "ns", "name", 80}, {&rest.Config{}, "", "name", 80}, {&rest.Config{}, "ns", "", 80},
			{&rest.Config{}, "ns", "name", 0}, {&rest.Config{}, "ns", "name", 65536},
		} {
			if _, err := open(context.Background(), tc.config, tc.ns, tc.name, tc.port); err == nil {
				t.Fatal("invalid arguments accepted")
			}
		}
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if _, err := open(ctx, nil, "ns", "pod", 80); !errors.Is(err, context.Canceled) {
			t.Fatalf("got %v", err)
		}
	}
}

func TestCanceledUpgrade(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(entered)
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	defer server.Close()
	defer close(release)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	result := make(chan error, 1)
	go func() { _, err := Pod(ctx, &rest.Config{Host: server.URL}, "ns", "pod", 80); result <- err }()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("upgrade did not start")
	}
	cancel()
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("got %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("cancellation did not interrupt upgrade")
	}
}

func TestConnectionLifecycle(t *testing.T) {
	for _, mode := range []string{"close", "cancel", "disconnect"} {
		t.Run(mode, func(t *testing.T) {
			remote := make(chan httpstream.Connection, 1)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/api/v1/namespaces/ns/pods/pod/portforward" || r.Method != http.MethodPost {
					t.Errorf("unexpected request: %s %s", r.Method, r.URL)
					http.NotFound(w, r)
					return
				}
				if _, err := httpstream.Handshake(r, w, []string{clientforward.PortForwardProtocolV1Name}); err != nil {
					return
				}
				conn := streamspdy.NewResponseUpgrader().UpgradeResponse(w, r, func(httpstream.Stream, <-chan struct{}) error { return nil })
				if conn == nil {
					return
				}
				defer conn.Close()
				remote <- conn
				<-conn.CloseChan()
			}))
			defer server.Close()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			c, err := Pod(ctx, &rest.Config{Host: server.URL}, "ns", "pod", 80)
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			if c.LocalPort() == 0 || c.Addr() != fmt.Sprintf("127.0.0.1:%d", c.LocalPort()) {
				t.Fatalf("invalid address: %s", c.Addr())
			}
			serverConn := <-remote
			switch mode {
			case "close":
				var group sync.WaitGroup
				for range 8 {
					group.Go(func() { _ = c.Close() })
				}
				group.Wait()
			case "cancel":
				cancel()
			case "disconnect":
				_ = serverConn.Close()
			}
			finished := make(chan error, 1)
			go func() { finished <- c.Wait() }()
			select {
			case err := <-finished:
				if mode == "close" && err != nil {
					t.Fatal(err)
				}
				if mode == "cancel" && !errors.Is(err, context.Canceled) {
					t.Fatalf("got %v", err)
				}
				if mode == "disconnect" && !errors.Is(err, clientforward.ErrLostConnectionToPod) {
					t.Fatalf("got %v", err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("forwarding did not stop")
			}
			dialCtx, stop := context.WithTimeout(context.Background(), time.Second)
			defer stop()
			if conn, err := (&net.Dialer{}).DialContext(dialCtx, "tcp", c.Addr()); err == nil {
				conn.Close()
				t.Fatal("listener remained open")
			}
		})
	}
}
