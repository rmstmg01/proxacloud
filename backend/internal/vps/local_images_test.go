package vps

import (
	"testing"

	"proxacloud/backend/internal/proxmox"
)

func TestSharedImageStorageAcceptsNFSWithoutSharedFlag(t *testing.T) {
	if !sharedImageStorage(proxmox.NodeStorage{StorageID: "cloud-images", Type: "nfs", Enabled: true, Active: true}, "cloud-images") {
		t.Fatal("expected active NFS cloud-images storage to count as shared")
	}
	if sharedImageStorage(proxmox.NodeStorage{StorageID: "cloud-images", Type: "nfs", Enabled: true, Active: false, Shared: true}, "cloud-images") {
		t.Fatal("inactive shared storage must not count as reachable")
	}
}

func TestLocalImportStorage(t *testing.T) {
	cases := []struct {
		item proxmox.NodeStorage
		want bool
	}{
		{proxmox.NodeStorage{StorageID: "local", Type: "dir", Content: "iso,vztmpl,import", Enabled: true, Active: true}, true},
		{proxmox.NodeStorage{StorageID: "local", Type: "dir", Content: "iso,vztmpl", Enabled: true, Active: true}, false},
		{proxmox.NodeStorage{StorageID: "local", Type: "dir", Content: "import", Enabled: true, Active: false}, false},
		{proxmox.NodeStorage{StorageID: "cloud-images", Type: "nfs", Content: "import", Enabled: true, Active: true}, false},
		{proxmox.NodeStorage{StorageID: "ceph", Type: "cephfs", Content: "import", Enabled: true, Active: true, Shared: true}, false},
	}
	for _, tc := range cases {
		if got := localImportStorage(tc.item); got != tc.want {
			t.Fatalf("localImportStorage(%+v) = %v, want %v", tc.item, got, tc.want)
		}
	}
}

func TestLocalImageNameIsDistinctFromSharedName(t *testing.T) {
	if got := localImageName("ubuntu 24.04 server cloudimg amd64", "local"); got != "ubuntu 24.04 server cloudimg amd64 (local)" {
		t.Fatalf("unexpected local image name %q", got)
	}
}
