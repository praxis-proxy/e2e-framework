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
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os/exec"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/BurntSushi/toml"
	"k8s.io/apimachinery/pkg/util/wait"
)

// DefaultRegistryImage is the default local registry server image.
const DefaultRegistryImage = "registry:2.8.3"
const registryOwnerLabel = "e2e-framework.kind.registry"

// LocalRegistry manages a Docker registry reachable from the host and Kind nodes.
// Create one with NewLocalRegistry. Operations on an instance must be serialized.
// Configure its fields before Start, then keep them unchanged until Delete.
type LocalRegistry struct {
	Name    string
	Network string
	Image   string
	// KindPath selects the Kind executable. Empty uses "kind".
	KindPath string
	hostPort string
}

// NewLocalRegistry describes a registry. Start provisions it; Delete cleans it up.
// An existing network may be shared. Existing containers are reused only when
// labeled as belonging to this named registry by this package.
func NewLocalRegistry(name, network string) *LocalRegistry {
	return &LocalRegistry{Name: name, Network: network, Image: DefaultRegistryImage}
}

// HostPort returns the host's loopback TCP port, valid after a successful Start.
func (r *LocalRegistry) HostPort() string { return r.hostPort }

// Ref returns an image reference reachable from both the host and wired nodes.
// Call only after Start; repoTag is a repository and tag, such as "echo:test".
func (r *LocalRegistry) Ref(repoTag string) string { return "127.0.0.1:" + r.hostPort + "/" + repoTag }

var registryName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]*$`)

func (r *LocalRegistry) validate() error {
	if !registryName.MatchString(r.Name) || !registryName.MatchString(r.Network) {
		return fmt.Errorf("registry and network names must contain only letters, digits, dot, underscore or dash and start with a letter or digit")
	}
	return nil
}

// Start creates or starts the registry, publishes a random loopback port, and
// waits up to 30 seconds for its HTTP API. It is idempotent. Register Delete even
// if Start fails, so any partially created resources can be cleaned up.
func (r *LocalRegistry) Start(ctx context.Context) error {
	if err := r.validate(); err != nil {
		return err
	}
	container, err := inspectRegistryObject(ctx, "container", r.Name)
	if err != nil {
		return err
	}
	if container != nil && container.Config.Labels[registryOwnerLabel] != r.Name {
		return fmt.Errorf("container %s is not owned by this registry", r.Name)
	}
	network, err := inspectRegistryObject(ctx, "network", r.Network)
	if err != nil {
		return err
	}
	if network == nil {
		if _, err := registryCommand(ctx, nil, "docker", "network", "create", "--driver", "bridge", "--label", registryOwnerLabel+"="+r.Name, r.Network); err != nil {
			return err
		}
	}
	if container == nil {
		image := r.Image
		if image == "" {
			image = DefaultRegistryImage
		}
		if strings.HasPrefix(image, "-") {
			return fmt.Errorf("invalid registry image %q", image)
		}
		if _, err := registryCommand(ctx, nil, "docker", "run", "--detach", "--name", r.Name, "--label", registryOwnerLabel+"="+r.Name,
			"--network", r.Network, "--network-alias", r.Name, "--publish", "127.0.0.1::5000", image); err != nil {
			return err
		}
	} else {
		if _, ok := container.NetworkSettings.Networks[r.Network]; !ok {
			return fmt.Errorf("registry %s is not attached to network %s", r.Name, r.Network)
		}
		if _, err := registryCommand(ctx, nil, "docker", "start", container.ID); err != nil {
			return err
		}
	}
	container, err = inspectRegistryObject(ctx, "container", r.Name)
	if err != nil {
		return err
	}
	if container == nil {
		return fmt.Errorf("registry %s disappeared after starting", r.Name)
	}
	bindings := container.NetworkSettings.Ports["5000/tcp"]
	if len(bindings) != 1 || bindings[0].HostIP != "127.0.0.1" {
		return fmt.Errorf("registry %s must publish port 5000 only on 127.0.0.1", r.Name)
	}
	port, err := strconv.Atoi(bindings[0].HostPort)
	if err != nil || port < 1 || port > 65535 {
		return fmt.Errorf("invalid registry host port %q", bindings[0].HostPort)
	}
	r.hostPort = bindings[0].HostPort
	client := &http.Client{Timeout: 2 * time.Second, Transport: &http.Transport{Proxy: nil}}
	defer client.CloseIdleConnections()
	var last error
	err = wait.PollUntilContextTimeout(ctx, 100*time.Millisecond, 30*time.Second, true, func(ctx context.Context) (bool, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://127.0.0.1:"+r.hostPort+"/v2/", nil)
		if err != nil {
			return false, err
		}
		response, err := client.Do(req)
		if err != nil {
			last = err
			return false, nil
		}
		response.Body.Close()
		if response.StatusCode != http.StatusOK {
			last = fmt.Errorf("registry API returned %s", response.Status)
			return false, nil
		}
		return true, nil
	})
	if err != nil {
		return fmt.Errorf("wait for registry %s: %w", r.Name, errors.Join(err, last))
	}
	return nil
}

// Push tags a local image and pushes it to a reference returned by Ref.
func (r *LocalRegistry) Push(ctx context.Context, localImage, ref string) error {
	if r.hostPort == "" {
		return fmt.Errorf("registry must be started before pushing")
	}
	prefix := "127.0.0.1:" + r.hostPort + "/"
	if !strings.HasPrefix(ref, prefix) || len(ref) == len(prefix) {
		return fmt.Errorf("image reference must belong to this registry: %q", ref)
	}
	if _, err := registryCommand(ctx, nil, "docker", "tag", localImage, ref); err != nil {
		return err
	}
	_, err := registryCommand(ctx, nil, "docker", "push", ref)
	return err
}

// WireCluster connects all nodes of an existing Kind cluster to the registry.
// It writes a hosts.toml entry and enables containerd's registry config directory
// if needed. Containerd is restarted only when its main configuration changes.
// Existing custom registry directories are preserved. Call after Start.
func (r *LocalRegistry) WireCluster(ctx context.Context, clusterName string) error {
	if err := r.validate(); err != nil {
		return err
	}
	if r.hostPort == "" {
		return fmt.Errorf("registry must be started before wiring a cluster")
	}
	if !registryName.MatchString(clusterName) {
		return fmt.Errorf("invalid Kind cluster name %q", clusterName)
	}
	kindPath := r.KindPath
	if kindPath == "" {
		kindPath = "kind"
	}
	output, err := registryCommand(ctx, nil, kindPath, "get", "nodes", "--name", clusterName)
	if err != nil {
		return err
	}
	nodes := strings.Fields(string(output))
	if len(nodes) == 0 {
		return fmt.Errorf("Kind cluster %s has no nodes", clusterName)
	}
	for _, node := range nodes {
		config, err := registryCommand(ctx, nil, "docker", "exec", node, "cat", "/etc/containerd/config.toml")
		if err != nil {
			return err
		}
		updated, root, err := registryConfig(config)
		if err != nil {
			return fmt.Errorf("node %s: %w", node, err)
		}
		info, err := inspectRegistryObject(ctx, "container", node)
		if err != nil {
			return err
		}
		if info == nil {
			return fmt.Errorf("Kind node %s disappeared", node)
		}
		if _, ok := info.NetworkSettings.Networks[r.Network]; !ok {
			if _, err := registryCommand(ctx, nil, "docker", "network", "connect", r.Network, node); err != nil {
				return err
			}
		}
		directory := path.Join(root, "127.0.0.1:"+r.hostPort)
		if _, err := registryCommand(ctx, nil, "docker", "exec", node, "mkdir", "-p", directory); err != nil {
			return err
		}
		hosts := fmt.Sprintf("[host.%q]\n  capabilities = [\"pull\", \"resolve\"]\n", "http://"+r.Name+":5000")
		if err := writeRegistryNodeFile(ctx, node, path.Join(directory, "hosts.toml"), []byte(hosts)); err != nil {
			return err
		}
		if updated != nil {
			if err := writeRegistryNodeFile(ctx, node, "/etc/containerd/config.toml", updated); err != nil {
				return err
			}
			if _, err := registryCommand(ctx, nil, "docker", "exec", node, "systemctl", "restart", "containerd"); err != nil {
				return err
			}
		}
	}
	return nil
}

// Delete removes this package's registry container and owned network. Destroy
// wired Kind clusters first: Docker refuses to remove a network with attached
// nodes. Shared networks are preserved. Repeated calls are safe; cleanup errors
// can be retried. Images and local image tags are left to the caller.
func (r *LocalRegistry) Delete(ctx context.Context) error {
	if err := r.validate(); err != nil {
		return err
	}
	container, err := inspectRegistryObject(ctx, "container", r.Name)
	if err != nil {
		return err
	}
	if container != nil {
		if container.Config.Labels[registryOwnerLabel] != r.Name {
			return fmt.Errorf("refusing to delete unowned container %s", r.Name)
		}
		if _, err := registryCommand(ctx, nil, "docker", "rm", "--force", "--volumes", container.ID); err != nil {
			return err
		}
	}
	r.hostPort = ""
	network, err := inspectRegistryObject(ctx, "network", r.Network)
	if err != nil {
		return err
	}
	if network != nil && network.Labels[registryOwnerLabel] == r.Name {
		_, err = registryCommand(ctx, nil, "docker", "network", "rm", network.ID)
	}
	return err
}

// registryConfig understands containerd config versions 1, 2 and 3. TOML parsing
// avoids duplicate config_path keys and preserves unrelated configuration values.
// A nil updated value means the directory was already configured.
func registryConfig(data []byte) (updated []byte, directory string, err error) {
	var config map[string]any
	if _, err := toml.Decode(string(data), &config); err != nil {
		return nil, "", fmt.Errorf("decode containerd configuration: %w", err)
	}
	if config == nil {
		config = make(map[string]any)
	}
	plugin := "cri"
	version, ok := config["version"].(int64)
	if config["version"] != nil && !ok {
		return nil, "", fmt.Errorf("containerd config version must be an integer")
	}
	switch version {
	case 0, 1:
	case 2:
		plugin = "io.containerd.grpc.v1.cri"
	case 3:
		plugin = "io.containerd.cri.v1.images"
	default:
		return nil, "", fmt.Errorf("unsupported containerd config version %d", version)
	}
	table := config
	for _, key := range []string{"plugins", plugin, "registry"} {
		if value, ok := table[key]; ok {
			next, ok := value.(map[string]any)
			if !ok {
				return nil, "", fmt.Errorf("containerd %s must be a TOML table", key)
			}
			table = next
		} else {
			next := make(map[string]any)
			table[key] = next
			table = next
		}
	}
	if value, ok := table["config_path"]; ok {
		directory, ok = value.(string)
		if !ok {
			return nil, "", fmt.Errorf("containerd config_path must be a string")
		}
	}
	if directory != "" {
		if !path.IsAbs(directory) || strings.Contains(directory, ":") {
			return nil, "", fmt.Errorf("containerd config_path must be a single absolute directory: %q", directory)
		}
		return nil, directory, nil
	}
	directory = "/etc/containerd/certs.d"
	table["config_path"] = directory
	var out bytes.Buffer
	if err := toml.NewEncoder(&out).Encode(config); err != nil {
		return nil, "", err
	}
	return out.Bytes(), directory, nil
}

func writeRegistryNodeFile(ctx context.Context, node, filename string, data []byte) error {
	// Pass the filename as an argument; never interpolate it into shell code.
	_, err := registryCommand(ctx, data, "docker", "exec", "-i", node, "sh", "-c", `cat > "$1"`, "sh", filename)
	return err
}

type registryObject struct {
	ID              string
	Labels          map[string]string
	Config          struct{ Labels map[string]string }
	NetworkSettings struct {
		Networks map[string]json.RawMessage
		Ports    map[string][]struct {
			HostIP   string `json:"HostIp"`
			HostPort string
		}
	}
}

func inspectRegistryObject(ctx context.Context, resource, name string) (*registryObject, error) {
	pattern := "^" + regexp.QuoteMeta(name) + "$"
	args := []string{resource, "ls"}
	if resource == "container" {
		args = append(args, "--all")
		pattern = "^/" + regexp.QuoteMeta(name) + "$"
	}
	args = append(args, "--filter", "name="+pattern, "--quiet")
	out, err := registryCommand(ctx, nil, "docker", args...)
	if err != nil {
		return nil, err
	}
	ids := strings.Fields(string(out))
	if len(ids) == 0 {
		return nil, nil
	}
	if len(ids) != 1 {
		return nil, fmt.Errorf("ambiguous Docker %s name %q", resource, name)
	}
	out, err = registryCommand(ctx, nil, "docker", resource, "inspect", "--format", "{{json .}}", ids[0])
	if err != nil {
		return nil, err
	}
	var object registryObject
	if err := json.Unmarshal(out, &object); err != nil {
		return nil, err
	}
	return &object, nil
}

func registryCommand(ctx context.Context, stdin []byte, binary string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, binary, args...)
	cmd.Stdin = bytes.NewReader(stdin)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("%s %s: %w: %s", binary, strings.Join(args, " "), errors.Join(ctx.Err(), err), stderr.String())
	}
	return stdout.Bytes(), nil
}
