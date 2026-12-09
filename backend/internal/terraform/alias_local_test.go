package terraform

import (
	"strings"
	"testing"
)

func TestCloudImageAliasTargetsUsesStandaloneNode(t *testing.T) {
	values := map[string]any{"proxmox_node_name": "pve2", "cloud_init_image": "local:import/ubuntu.img"}
	targets := cloudImageAliasTargets(values, "10.0.0.1")
	if len(targets) != 1 || targets[0].Host != "10.0.0.1" || targets[0].NodeName != "pve2" {
		t.Fatalf("unexpected targets: %#v", targets)
	}
}

func TestCloudImageAliasTargetsListsEachClusterNode(t *testing.T) {
	values := map[string]any{"nodes": []any{
		map[string]any{"proxmox_node_name": "pve1", "proxmox_node_address": "10.0.0.11"},
		map[string]any{"proxmox_node_name": "pve2"},
		map[string]any{"proxmox_node_name": "pve1", "proxmox_node_address": "10.0.0.11"},
	}}
	targets := cloudImageAliasTargets(values, "10.0.0.1")
	if len(targets) != 2 || targets[0].Host != "10.0.0.11" || targets[1].Host != "10.0.0.1" || targets[1].NodeName != "pve2" {
		t.Fatalf("unexpected targets: %#v", targets)
	}
}

func TestCloudImageAliasCommandResolvesStoragePath(t *testing.T) {
	command := cloudImageAliasCommand("local", "ubuntu-24.04.img", "pve2")
	for _, want := range []string{`pvesh get "/storage/$storage"`, `source="$base/import/$file"`, `ssh -o BatchMode=yes`, `target="${source%.img}.$format"`} {
		if !strings.Contains(command, want) {
			t.Fatalf("alias command missing %q:\n%s", want, command)
		}
	}
	if strings.Contains(command, "%!") {
		t.Fatalf("alias command has a formatting error:\n%s", command)
	}
}
