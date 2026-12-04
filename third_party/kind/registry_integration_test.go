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

package kind

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/BurntSushi/toml"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/client-go/kubernetes"
)

func registryTestContext(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	t.Cleanup(cancel)
	return ctx
}

func registryCleanup(t *testing.T, fn func(context.Context) error) {
	t.Helper()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		if err := fn(ctx); err != nil {
			t.Error(err)
		}
	})
}

func TestLocalRegistryInKind(t *testing.T) {
	ctx := registryTestContext(t)
	name := fmt.Sprintf("registry-%d", time.Now().UnixNano())
	r := NewLocalRegistry(name, name)
	registryCleanup(t, r.Delete)
	if err := r.Start(ctx); err != nil {
		t.Fatal(err)
	}
	port := r.HostPort()
	if err := r.Start(ctx); err != nil {
		t.Fatal(err)
	}
	if port != r.HostPort() {
		t.Fatal("repeated Start changed the published port")
	}
	t.Log("registry ready on port", port)
	cluster := NewCluster(name)
	cluster.SetDefaults()
	registryCleanup(t, cluster.Destroy)
	if _, err := cluster.Create(ctx); err != nil {
		t.Fatal(err)
	}
	t.Log("Kind cluster created")
	nodes, err := registryCommand(ctx, nil, "kind", "get", "nodes", "--name", name)
	if err != nil {
		t.Fatal(err)
	}
	node := strings.Fields(string(nodes))[0]
	// Exercise the config update/restart path on this disposable node, even when
	// its image already enables registry config directories by default.
	source, err := registryCommand(ctx, nil, "docker", "exec", node, "cat", "/etc/containerd/config.toml")
	if err != nil {
		t.Fatal(err)
	}
	var config map[string]any
	if _, err := toml.Decode(string(source), &config); err != nil {
		t.Fatal(err)
	}
	version, _ := config["version"].(int64)
	plugin := "io.containerd.grpc.v1.cri"
	if version == 3 {
		plugin = "io.containerd.cri.v1.images"
	}
	plugins := config["plugins"].(map[string]any)
	if table, ok := plugins[plugin].(map[string]any); ok {
		if registry, ok := table["registry"].(map[string]any); ok {
			registry["config_path"] = ""
		}
	}
	var edited bytes.Buffer
	if err := toml.NewEncoder(&edited).Encode(config); err != nil {
		t.Fatal(err)
	}
	if err := writeRegistryNodeFile(ctx, node, "/etc/containerd/config.toml", edited.Bytes()); err != nil {
		t.Fatal(err)
	}
	if err := r.WireCluster(ctx, name); err != nil {
		t.Fatal(err)
	}
	pid, err := registryCommand(ctx, nil, "docker", "exec", node, "systemctl", "show", "--property=MainPID", "--value", "containerd")
	if err != nil {
		t.Fatal(err)
	}
	if err := r.WireCluster(ctx, name); err != nil {
		t.Fatal(err)
	}
	nextPID, err := registryCommand(ctx, nil, "docker", "exec", node, "systemctl", "show", "--property=MainPID", "--value", "containerd")
	if err != nil || !bytes.Equal(pid, nextPID) {
		t.Fatalf("repeated wiring restarted containerd: %s -> %s, %v", pid, nextPID, err)
	}
	t.Logf("registry wired to containerd config version %d", version)
	if _, err := registryCommand(ctx, nil, "docker", "pull", "busybox:1.37.0"); err != nil {
		t.Fatal(err)
	}
	ref := r.Ref("echo:test")
	registryCleanup(t, func(ctx context.Context) error {
		_, err := registryCommand(ctx, nil, "docker", "image", "rm", ref)
		return err
	})
	if err := r.Push(ctx, "busybox:1.37.0", ref); err != nil {
		t.Fatal(err)
	}
	client, err := kubernetes.NewForConfig(cluster.KubernetesRestConfig())
	if err != nil {
		t.Fatal(err)
	}
	// Do not depend on the asynchronous creation of the namespace's default
	// service account immediately after bootstrapping/restarting the runtime.
	if _, err := client.CoreV1().ServiceAccounts("default").Create(ctx, &corev1.ServiceAccount{
		ObjectMeta: metav1.ObjectMeta{Name: "registry-test"},
	}, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	automount := false
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "registry-pull", Namespace: "default"}, Spec: corev1.PodSpec{
		ServiceAccountName: "registry-test", AutomountServiceAccountToken: &automount,
		RestartPolicy: corev1.RestartPolicyNever,
		Containers:    []corev1.Container{{Name: "test", Image: ref, ImagePullPolicy: corev1.PullAlways, Command: []string{"sh", "-c", "echo registry-ok"}}},
	}}
	if _, err := client.CoreV1().Pods("default").Create(ctx, pod, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := wait.PollUntilContextTimeout(ctx, time.Second, 2*time.Minute, true, func(ctx context.Context) (bool, error) {
		pod, err := client.CoreV1().Pods("default").Get(ctx, "registry-pull", metav1.GetOptions{})
		if err != nil {
			return false, err
		}
		if pod.Status.Phase == corev1.PodFailed {
			return false, fmt.Errorf("Pod failed: %+v", pod.Status)
		}
		return pod.Status.Phase == corev1.PodSucceeded, nil
	}); err != nil {
		pod, _ := client.CoreV1().Pods("default").Get(ctx, "registry-pull", metav1.GetOptions{})
		if pod != nil {
			t.Logf("Pod status: %+v", pod.Status)
		}
		t.Fatal(err)
	}
	logs, err := client.CoreV1().Pods("default").GetLogs("registry-pull", &corev1.PodLogOptions{}).DoRaw(ctx)
	if err != nil || string(logs) != "registry-ok\n" {
		t.Fatalf("logs: %q, %v", logs, err)
	}
	t.Log("workload pulled and ran with imagePullPolicy Always")
	if err := cluster.Destroy(ctx); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := r.Delete(ctx); err != nil {
			t.Fatal(err)
		}
	}
	for _, resource := range []string{"container", "network"} {
		object, err := inspectRegistryObject(ctx, resource, name)
		if err != nil || object != nil {
			t.Fatalf("%s remained after cleanup: %+v, %v", resource, object, err)
		}
	}
}

func TestLocalRegistryPreservesSharedNetwork(t *testing.T) {
	ctx := registryTestContext(t)
	name := fmt.Sprintf("registry-shared-%d", time.Now().UnixNano())
	if _, err := registryCommand(ctx, nil, "docker", "network", "create", name); err != nil {
		t.Fatal(err)
	}
	registryCleanup(t, func(ctx context.Context) error {
		_, err := registryCommand(ctx, nil, "docker", "network", "rm", name)
		return err
	})
	r := NewLocalRegistry(name, name)
	registryCleanup(t, r.Delete)
	if err := r.Start(ctx); err != nil {
		t.Fatal(err)
	}
	if err := r.Delete(ctx); err != nil {
		t.Fatal(err)
	}
	if network, err := inspectRegistryObject(ctx, "network", name); err != nil || network == nil {
		t.Fatalf("shared network removed: %v", err)
	}
}

func TestLocalRegistryRefusesUnownedContainer(t *testing.T) {
	ctx := registryTestContext(t)
	name := fmt.Sprintf("registry-unowned-%d", time.Now().UnixNano())
	if _, err := registryCommand(ctx, nil, "docker", "create", "--name", name, DefaultRegistryImage); err != nil {
		t.Fatal(err)
	}
	registryCleanup(t, func(ctx context.Context) error {
		_, err := registryCommand(ctx, nil, "docker", "rm", "--volumes", name)
		return err
	})
	r := NewLocalRegistry(name, name)
	if err := r.Start(ctx); err == nil {
		t.Fatal("reused unowned container")
	}
	if err := r.Delete(ctx); err == nil {
		t.Fatal("deleted unowned container")
	}
	if container, err := inspectRegistryObject(ctx, "container", name); err != nil || container == nil {
		t.Fatalf("unowned container removed: %v", err)
	}
}
