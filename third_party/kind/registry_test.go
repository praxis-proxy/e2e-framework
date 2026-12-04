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
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/BurntSushi/toml"
)

func TestRegistryContainerdConfig(t *testing.T) {
	for _, tc := range []struct {
		version int
		plugin  string
	}{{1, "cri"}, {2, "io.containerd.grpc.v1.cri"}, {3, "io.containerd.cri.v1.images"}} {
		t.Run(fmt.Sprint(tc.version), func(t *testing.T) {
			source := fmt.Sprintf("version = %d\n[debug]\nlevel = \"info\"\n[plugins.%q.registry]\nconfig_path = \"\"\n", tc.version, tc.plugin)
			updated, root, err := registryConfig([]byte(source))
			if err != nil {
				t.Fatal(err)
			}
			if root != "/etc/containerd/certs.d" || updated == nil {
				t.Fatalf("got root %q, updated %s", root, updated)
			}
			var config map[string]any
			if _, err := toml.Decode(string(updated), &config); err != nil {
				t.Fatal(err)
			}
			if config["debug"].(map[string]any)["level"] != "info" {
				t.Fatal("unrelated configuration was lost")
			}
			registry := config["plugins"].(map[string]any)[tc.plugin].(map[string]any)["registry"].(map[string]any)
			if registry["config_path"] != root {
				t.Fatal("config_path not written to the correct plugin")
			}
			second, secondRoot, err := registryConfig(updated)
			if err != nil || second != nil || secondRoot != root {
				t.Fatalf("not idempotent: %s %q %v", second, secondRoot, err)
			}
		})
	}
}

func TestRegistryConfigPreservesCustomPath(t *testing.T) {
	source := `version = 3
[plugins."io.containerd.cri.v1.images".registry]
config_path = "/custom registry/certs"
`
	updated, root, err := registryConfig([]byte(source))
	if err != nil || updated != nil || root != "/custom registry/certs" {
		t.Fatalf("got %s, %q, %v", updated, root, err)
	}
}

func TestRegistryConfigLegacyDefault(t *testing.T) {
	if updated, _, err := registryConfig(nil); err != nil || updated == nil {
		t.Fatalf("empty legacy config: %s, %v", updated, err)
	}
}

func TestRegistryConfigErrors(t *testing.T) {
	for _, source := range []string{
		"version = 99", `version = "3"`, "[broken",
		"version = 3\nplugins = 1",
		`version = 3
[plugins."io.containerd.cri.v1.images".registry]
config_path = ["/etc/certs"]`,
		`version = 3
[plugins."io.containerd.cri.v1.images".registry]
config_path = "relative"`,
		`version = 3
[plugins."io.containerd.cri.v1.images".registry]
config_path = "/one:/two"`,
		`version = 2
[plugins."io.containerd.grpc.v1.cri".registry]
config_path = ""
config_path = "/another"`,
	} {
		if _, _, err := registryConfig([]byte(source)); err == nil {
			t.Fatalf("accepted invalid config %s", source)
		}
	}
}

func TestRegistryValidation(t *testing.T) {
	for _, name := range []string{"", "-option", "with spaces", "../registry"} {
		r := NewLocalRegistry(name, "network")
		if err := r.Start(context.Background()); err == nil {
			t.Fatalf("accepted invalid name %q", name)
		}
	}
	r := NewLocalRegistry("registry", "network")
	if err := r.WireCluster(context.Background(), "cluster"); err == nil {
		t.Fatal("wired before Start")
	}
	if err := r.Push(context.Background(), "image", "ref"); err == nil {
		t.Fatal("pushed before Start")
	}
	r.hostPort = "5001"
	if err := r.Push(context.Background(), "image", "example.com/image"); err == nil || !strings.Contains(err.Error(), "this registry") {
		t.Fatalf("accepted unrelated ref: %v", err)
	}
}
