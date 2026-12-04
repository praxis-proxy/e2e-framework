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

// Package portforward opens local TCP connections to Kubernetes Pods and Services.
package portforward

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	clientforward "k8s.io/client-go/tools/portforward"
	"k8s.io/client-go/transport/spdy"
)

// Connection owns a single port-forward bound to a random port on 127.0.0.1.
// Use Pod or Service to create one. Close it when finished, or cancel the context
// used to open it. A Connection may be used concurrently by multiple goroutines.
type Connection struct {
	localPort int
	cancel    context.CancelFunc
	done      chan struct{}
	err       error // published by closing done
}

// LocalPort returns the allocated local TCP port.
func (c *Connection) LocalPort() int { return c.localPort }

// Addr returns the local host:port address.
func (c *Connection) Addr() string {
	return net.JoinHostPort("127.0.0.1", strconv.Itoa(c.localPort))
}

// Close stops forwarding and waits for the listener and transport to close.
// It is safe to call Close more than once. Use Wait to inspect termination errors.
func (c *Connection) Close() error {
	c.cancel()
	<-c.done
	return nil
}

// Wait blocks until forwarding stops. It returns nil after Close, the caller's
// context error after cancellation, or the transport error if the connection fails.
// It does not report errors from individual forwarded TCP connections.
func (c *Connection) Wait() error {
	<-c.done
	return c.err
}

// Pod forwards a Pod's TCP port to a random local port. It returns once the
// listener is ready. The context controls both setup and the connection lifetime.
// The Pod must already be running; this function does not wait for readiness.
func Pod(ctx context.Context, config *rest.Config, namespace, name string, port int) (*Connection, error) {
	if err := validate(ctx, config, namespace, name, port); err != nil {
		return nil, err
	}
	client, err := kubernetes.NewForConfig(config)
	if err != nil {
		return nil, err
	}
	return open(ctx, config, client, namespace, name, port)
}

// Service forwards a numeric Service TCP port through one of its ready, running
// Pods, resolving numeric or named targetPort values. The Service must have a
// selector. It returns an error immediately if no ready Pod exists and does not
// reconnect if that Pod disappears. The context controls the connection lifetime.
func Service(ctx context.Context, config *rest.Config, namespace, name string, port int) (*Connection, error) {
	if err := validate(ctx, config, namespace, name, port); err != nil {
		return nil, err
	}
	client, err := kubernetes.NewForConfig(config)
	if err != nil {
		return nil, err
	}
	svc, err := client.CoreV1().Services(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return nil, fmt.Errorf("get service %s/%s: %w", namespace, name, err)
	}
	if len(svc.Spec.Selector) == 0 {
		return nil, fmt.Errorf("service %s/%s has no Pod selector", namespace, name)
	}
	servicePort, err := findServicePort(svc, port)
	if err != nil {
		return nil, err
	}
	pods, err := client.CoreV1().Pods(namespace).List(ctx, metav1.ListOptions{LabelSelector: labels.SelectorFromSet(svc.Spec.Selector).String()})
	if err != nil {
		return nil, fmt.Errorf("list Pods for service %s/%s: %w", namespace, name, err)
	}
	for i := range pods.Items {
		pod := &pods.Items[i]
		if !ready(pod) {
			continue
		}
		target, err := targetPort(pod, servicePort)
		if err != nil {
			return nil, fmt.Errorf("service %s/%s: %w", namespace, name, err)
		}
		return open(ctx, config, client, namespace, pod.Name, target)
	}
	return nil, fmt.Errorf("no ready running Pod backing service %s/%s", namespace, name)
}

func validate(ctx context.Context, config *rest.Config, namespace, name string, port int) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if config == nil {
		return fmt.Errorf("REST config is required")
	}
	if namespace == "" || name == "" {
		return fmt.Errorf("namespace and name are required")
	}
	if port < 1 || port > 65535 {
		return fmt.Errorf("TCP port must be between 1 and 65535: %d", port)
	}
	return nil
}

func findServicePort(svc *corev1.Service, port int) (corev1.ServicePort, error) {
	for _, p := range svc.Spec.Ports {
		if int(p.Port) == port && (p.Protocol == corev1.ProtocolTCP || p.Protocol == "") {
			return p, nil
		}
	}
	return corev1.ServicePort{}, fmt.Errorf("service %s/%s has no TCP port %d", svc.Namespace, svc.Name, port)
}

func ready(pod *corev1.Pod) bool {
	if pod.DeletionTimestamp != nil || pod.Status.Phase != corev1.PodRunning {
		return false
	}
	for _, condition := range pod.Status.Conditions {
		if condition.Type == corev1.PodReady {
			return condition.Status == corev1.ConditionTrue
		}
	}
	return false
}

func targetPort(pod *corev1.Pod, port corev1.ServicePort) (int, error) {
	if port.TargetPort.Type == intstr.Int {
		target := int(port.TargetPort.IntVal)
		if target == 0 {
			target = int(port.Port)
		}
		if target < 1 || target > 65535 {
			return 0, fmt.Errorf("invalid target TCP port %d", target)
		}
		return target, nil
	}
	containers := append([]corev1.Container(nil), pod.Spec.Containers...)
	for _, container := range pod.Spec.InitContainers {
		if container.RestartPolicy != nil && *container.RestartPolicy == corev1.ContainerRestartPolicyAlways {
			containers = append(containers, container)
		}
	}
	for _, container := range containers {
		for _, p := range container.Ports {
			if p.Name == port.TargetPort.StrVal && (p.Protocol == corev1.ProtocolTCP || p.Protocol == "") {
				return int(p.ContainerPort), nil
			}
		}
	}
	return 0, fmt.Errorf("Pod %s/%s has no TCP port named %q", pod.Namespace, pod.Name, port.TargetPort.StrVal)
}

func open(ctx context.Context, config *rest.Config, client kubernetes.Interface, namespace, name string, port int) (*Connection, error) {
	sessionCtx, cancel := context.WithCancel(ctx)
	transport, upgrader, err := newTransport(sessionCtx, config)
	if err != nil {
		cancel()
		return nil, err
	}
	u := client.CoreV1().RESTClient().Post().Resource("pods").Namespace(namespace).Name(name).SubResource("portforward").URL()
	dialer := spdy.NewDialer(upgrader, &http.Client{Transport: transport}, http.MethodPost, u)
	readyCh := make(chan struct{})
	fw, err := clientforward.NewOnAddressesWithContext(sessionCtx, dialer, []string{"127.0.0.1"}, []string{"0:" + strconv.Itoa(port)}, readyCh, io.Discard, io.Discard)
	if err != nil {
		cancel()
		return nil, err
	}
	c := &Connection{cancel: cancel, done: make(chan struct{})}
	go func() {
		err := fw.ForwardPorts()
		if ctx.Err() != nil {
			err = ctx.Err()
		} else if sessionCtx.Err() != nil {
			err = nil // Close may close the socket before the stop signal is observed.
		}
		if err != nil {
			c.err = fmt.Errorf("port-forward Pod %s/%s: %w", namespace, name, err)
		}
		cancel()
		close(c.done)
	}()
	select {
	case <-readyCh:
		ports, err := fw.GetPorts()
		if err != nil {
			_ = c.Close()
			return nil, err
		}
		if err := ctx.Err(); err != nil {
			_ = c.Close()
			return nil, err
		}
		c.localPort = int(ports[0].Local)
		return c, nil
	case <-c.done:
		return nil, c.Wait()
	case <-ctx.Done():
		_ = c.Close()
		return nil, ctx.Err()
	}
}
