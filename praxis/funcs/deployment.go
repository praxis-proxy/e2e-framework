package funcs

import (
	"context"
	"fmt"
	"time"

	"github.com/praxis-proxy/e2e-framework/klient"
	"github.com/praxis-proxy/e2e-framework/klient/k8s/resources"
	"github.com/praxis-proxy/e2e-framework/pkg/env"
	"github.com/praxis-proxy/e2e-framework/pkg/envconf"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/util/retry"
)

// Generic Deployment mutation helpers (get → modify → update). They target a
// container by name, falling back to the first container when name is empty.

// RestartDeployment forces a rollout by stamping a restart annotation on the pod
// template (the Go equivalent of `kubectl rollout restart deployment/name`).
func RestartDeployment(namespace, name string) env.Func {
	return func(ctx context.Context, cfg *envconf.Config) (context.Context, error) {
		r, err := newResources(cfg)
		if err != nil {
			return ctx, err
		}
		return ctx, restartDeployment(ctx, r, namespace, name)
	}
}

// SetDeploymentEnv adds or overrides environment variables on a container.
func SetDeploymentEnv(namespace, name, container string, vars map[string]string) env.Func {
	return mutateDeployment(namespace, name, func(c *corev1.Container) {
		for k, v := range vars {
			setEnvVar(c, k, v)
		}
	}, container)
}

// SetDeploymentArgs replaces a container's args wholesale.
func SetDeploymentArgs(namespace, name, container string, args []string) env.Func {
	return mutateDeployment(namespace, name, func(c *corev1.Container) {
		c.Args = args
	}, container)
}

// SetDeploymentCommand replaces a container's command (entrypoint).
func SetDeploymentCommand(namespace, name, container string, command []string) env.Func {
	return mutateDeployment(namespace, name, func(c *corev1.Container) {
		c.Command = command
	}, container)
}

// SetDeploymentImage sets a container's image.
func SetDeploymentImage(namespace, name, container, image string) env.Func {
	return mutateDeployment(namespace, name, func(c *corev1.Container) {
		c.Image = image
	}, container)
}

// SetDeploymentImagePullPolicy sets a container's imagePullPolicy.
func SetDeploymentImagePullPolicy(namespace, name, container string, policy corev1.PullPolicy) env.Func {
	return mutateDeployment(namespace, name, func(c *corev1.Container) {
		c.ImagePullPolicy = policy
	}, container)
}

// MountConfigMapVolume mounts a ConfigMap into a Deployment's container at mountPath
// (volume named after the ConfigMap), idempotently — the service-ca-style CA trust a
// gateway needs to verify serving certs. No-op if the Deployment is absent.
func MountConfigMapVolume(namespace, deployment, container, configMap, mountPath string) env.Func {
	return func(ctx context.Context, cfg *envconf.Config) (context.Context, error) {
		r, err := newResources(cfg)
		if err != nil {
			return ctx, err
		}
		err = retry.RetryOnConflict(retry.DefaultRetry, func() error {
			var dep appsv1.Deployment
			if getErr := r.Get(ctx, deployment, namespace, &dep); getErr != nil {
				return getErr
			}
			spec := &dep.Spec.Template.Spec
			for i := range spec.Volumes {
				if spec.Volumes[i].Name == configMap {
					return nil // already mounted
				}
			}
			spec.Volumes = append(spec.Volumes, corev1.Volume{
				Name: configMap,
				VolumeSource: corev1.VolumeSource{
					ConfigMap: &corev1.ConfigMapVolumeSource{
						LocalObjectReference: corev1.LocalObjectReference{Name: configMap},
					},
				},
			})
			idx, idxErr := containerIndex(spec.Containers, container)
			if idxErr != nil {
				return idxErr
			}
			spec.Containers[idx].VolumeMounts = append(spec.Containers[idx].VolumeMounts, corev1.VolumeMount{
				Name: configMap, MountPath: mountPath, ReadOnly: true,
			})
			return r.Update(ctx, &dep)
		})
		if apierrors.IsNotFound(err) {
			return ctx, nil // gateway Deployment not present; nothing to mount
		}
		if err != nil {
			return ctx, fmt.Errorf("mount configmap %s into %s/%s: %w", configMap, namespace, deployment, err)
		}
		return ctx, nil
	}
}

// mutateDeployment gets a Deployment, applies fn to the selected container, and
// updates it. The target container is matched by name, or the first container when
// name is empty.
func mutateDeployment(namespace, name string, fn func(*corev1.Container), container string) env.Func {
	return func(ctx context.Context, cfg *envconf.Config) (context.Context, error) {
		r, err := newResources(cfg)
		if err != nil {
			return ctx, err
		}
		// Retry on conflict: a freshly-applied Deployment churns as controllers
		// reconcile it, so a Get→modify→Update can lose the optimistic-concurrency race.
		if err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
			var dep appsv1.Deployment
			if err := r.Get(ctx, name, namespace, &dep); err != nil {
				return err
			}
			idx, err := containerIndex(dep.Spec.Template.Spec.Containers, container)
			if err != nil {
				return err
			}
			fn(&dep.Spec.Template.Spec.Containers[idx])
			return r.Update(ctx, &dep)
		}); err != nil {
			return ctx, fmt.Errorf("update deployment %s/%s: %w", namespace, name, err)
		}
		return ctx, nil
	}
}

func containerIndex(containers []corev1.Container, name string) (int, error) {
	if len(containers) == 0 {
		return 0, fmt.Errorf("no containers")
	}
	if name == "" {
		return 0, nil
	}
	for i := range containers {
		if containers[i].Name == name {
			return i, nil
		}
	}
	return 0, fmt.Errorf("container %q not found", name)
}

func setEnvVar(c *corev1.Container, key, value string) {
	for i := range c.Env {
		if c.Env[i].Name == key {
			c.Env[i].Value = value
			c.Env[i].ValueFrom = nil
			return
		}
	}
	c.Env = append(c.Env, corev1.EnvVar{Name: key, Value: value})
}

// WaitForDeploymentRolledOut blocks until a Deployment is Available (alias that
// reads naturally after a restart). See WaitForDeploymentAvailable.
func WaitForDeploymentRolledOut(namespace, name string, timeout time.Duration) env.Func {
	return WaitForDeploymentAvailable(namespace, name, timeout)
}

// ScaleDeployment sets a Deployment's replica count and returns without
// waiting. Callers that need the rollout to settle follow with
// WaitDeploymentRollout.
func ScaleDeployment(ctx context.Context, c klient.Client, namespace, name string, replicas int32) error {
	var dep appsv1.Deployment
	if err := c.Resources().Get(ctx, name, namespace, &dep); err != nil {
		return fmt.Errorf("get deployment %s/%s: %w", namespace, name, err)
	}
	dep.Spec.Replicas = &replicas
	if err := c.Resources().Update(ctx, &dep); err != nil {
		return fmt.Errorf("scale deployment %s/%s: %w", namespace, name, err)
	}
	return nil
}

// WaitDeploymentRollout blocks until a Deployment has observed its latest
// generation and all desired replicas are updated and available (or, for a
// scale-to-zero, until no replicas or matching pods remain, including terminating
// pods). Unlike WaitForDeploymentAvailable
// it is a klient-direct helper for use inside feature Assess callbacks.
func WaitDeploymentRollout(ctx context.Context, c klient.Client, namespace, name string, timeout time.Duration) error {
	return Poll(ctx, timeout, 3*time.Second, "deployment "+namespace+"/"+name+" rollout", func(ctx context.Context) (bool, error) {
		var dep appsv1.Deployment
		if err := c.Resources().Get(ctx, name, namespace, &dep); err != nil {
			return false, err
		}
		if dep.Status.ObservedGeneration < dep.Generation {
			return false, nil
		}
		want := int32(1)
		if dep.Spec.Replicas != nil {
			want = *dep.Spec.Replicas
		}
		if dep.Status.UpdatedReplicas != want ||
			dep.Status.AvailableReplicas != want ||
			dep.Status.Replicas != want {
			return false, nil
		}
		if want == 0 {
			// Deployment counters exclude terminating pods. Wait for deletion
			// too, or a subsequent Service port-forward can select an old pod
			// whose listener has stopped and stay pinned to it after scale-up.
			selector, err := metav1.LabelSelectorAsSelector(dep.Spec.Selector)
			if err != nil {
				return false, err
			}
			var pods corev1.PodList
			if err := c.Resources().WithNamespace(namespace).List(ctx, &pods, resources.WithLabelSelector(selector.String())); err != nil {
				return false, err
			}
			return len(pods.Items) == 0, nil
		}
		return true, nil
	})
}

// WaitDeploymentAvailable blocks until a Deployment reports its Available
// condition true. It is the klient-direct form of WaitForDeploymentAvailable
// for feature Assess callbacks that already hold a client.
func WaitDeploymentAvailable(ctx context.Context, c klient.Client, namespace, name string, timeout time.Duration) error {
	return Poll(ctx, timeout, 3*time.Second, "deployment "+namespace+"/"+name+" available", func(ctx context.Context) (bool, error) {
		var dep appsv1.Deployment
		if err := c.Resources().Get(ctx, name, namespace, &dep); err != nil {
			return false, err
		}
		for _, condition := range dep.Status.Conditions {
			if condition.Type == appsv1.DeploymentAvailable {
				return condition.Status == corev1.ConditionTrue, nil
			}
		}
		return false, nil
	})
}
