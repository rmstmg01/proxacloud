package vps

import (
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strings"

	"proxacloud/backend/internal/proxmox"
)

// Local cloud images are a fallback. Shared cloud-images NFS storage stays the
// primary source; a node's local import storage is scanned only when that node
// has no active shared cloud-images storage or cannot read it. A local image
// can only boot on the nodes that hold it, so VPS placement is limited to them.

const (
	imagePlacementShared = "shared"
	imagePlacementLocal  = "local"
)

type localImageLocation struct {
	CredentialID int64
	NodeName     string
	StorageID    string
}

type localStorageScan struct {
	CredentialID int64
	NodeName     string
	StorageID    string
	Content      []proxmox.StorageContent
}

func imageNodeKey(credentialID int64, nodeName string) string {
	return fmt.Sprintf("%d:%s", credentialID, strings.ToLower(strings.TrimSpace(nodeName)))
}

func nodeIsOnline(node proxmox.Node) bool {
	status := strings.TrimSpace(node.Status)
	return status == "" || strings.EqualFold(status, "online")
}

// sharedImageStorage reports whether item is the active shared image storage.
// NFS counts as shared even when the API omits the shared flag (see
// clusters.eligibleCloudImagesStorage).
func sharedImageStorage(item proxmox.NodeStorage, storageID string) bool {
	if !strings.EqualFold(strings.TrimSpace(item.StorageID), storageID) || !item.Enabled || !item.Active {
		return false
	}
	return item.Shared || strings.EqualFold(strings.TrimSpace(item.Type), "nfs")
}

// localImportStorage reports whether item is node-local storage that can hold
// import content, such as the default "local" directory storage.
func localImportStorage(item proxmox.NodeStorage) bool {
	if !item.Enabled || !item.Active || item.Shared || strings.EqualFold(strings.TrimSpace(item.Type), "nfs") {
		return false
	}
	for _, content := range strings.Split(item.Content, ",") {
		if strings.EqualFold(strings.TrimSpace(content), defaultCloudImageContentType) {
			return true
		}
	}
	return false
}

func localImageName(baseName, storageID string) string {
	return fmt.Sprintf("%s (%s)", strings.TrimSpace(baseName), strings.TrimSpace(storageID))
}

// DiscoverImagesAutomatically discovers images on the shared cloud-images
// storage, then scans local import storage on every online node that cannot
// use the shared storage.
func (s *Service) DiscoverImagesAutomatically(storageID ...string) ([]CloudInitImage, error) {
	selectedStorageID := defaultCloudImageStorageID
	if len(storageID) > 0 && strings.TrimSpace(storageID[0]) != "" {
		selectedStorageID = strings.TrimSpace(storageID[0])
	}
	nodes, err := s.nodes.ListEnabledNodes()
	if err != nil {
		return nil, fmt.Errorf("list enabled Proxmox nodes: %w", err)
	}
	storage, err := s.proxmoxCredentials.ListStorageInventory()
	if err != nil {
		return nil, fmt.Errorf("list Proxmox storage inventory: %w", err)
	}
	sharedNodes := make(map[string]bool)
	for _, item := range storage.Items {
		if sharedImageStorage(item, selectedStorageID) {
			sharedNodes[imageNodeKey(item.CredentialID, item.NodeName)] = true
		}
	}
	// Nodes whose storage inventory could not be read are left alone: their
	// local image locations keep their last known state.
	unreachable := make(map[string]bool)
	for _, item := range storage.Errors {
		unreachable[imageNodeKey(item.CredentialID, item.NodeName)] = true
	}
	sort.Slice(nodes, func(i, j int) bool {
		left := nodes[i].MemoryTotalBytes - nodes[i].MemoryUsedBytes
		right := nodes[j].MemoryTotalBytes - nodes[j].MemoryUsedBytes
		return left > right
	})

	var sharedImages []CloudInitImage
	sharedDiscovered := false
	var sharedErr error
	fallbackNodes := make([]proxmox.Node, 0)
	sharedOKNodes := make([]proxmox.Node, 0)
	for _, node := range nodes {
		key := imageNodeKey(node.CredentialID, node.NodeName)
		if node.CredentialID <= 0 || !nodeIsOnline(node) || unreachable[key] {
			continue
		}
		if !sharedNodes[key] {
			fallbackNodes = append(fallbackNodes, node)
			continue
		}
		if sharedDiscovered {
			// Shared storage is one datastore; listing it once is enough.
			sharedOKNodes = append(sharedOKNodes, node)
			continue
		}
		images, discoverErr := s.DiscoverImages(node.CredentialID, node.NodeName, selectedStorageID)
		if discoverErr != nil {
			// The node lists the shared storage but cannot read it: treat the
			// NFS as unreachable from this node and fall back to local storage.
			sharedErr = discoverErr
			fallbackNodes = append(fallbackNodes, node)
			continue
		}
		for i := range images {
			images[i].Placement = imagePlacementShared
		}
		sharedImages = images
		sharedDiscovered = true
		sharedOKNodes = append(sharedOKNodes, node)
	}

	localImages, localErr := s.discoverLocalFallbackImages(fallbackNodes, sharedOKNodes, storage.Items)
	if localErr != nil {
		return nil, localErr
	}
	if !sharedDiscovered && len(localImages) == 0 {
		if sharedErr != nil {
			return nil, fmt.Errorf("discover shared cloud images from eligible Proxmox nodes: %w; no local fallback images were found either", sharedErr)
		}
		return nil, fmt.Errorf("no eligible online Proxmox node can access shared %s storage, and no local import storage holds a cloud image", selectedStorageID)
	}
	out := append(sharedImages, localImages...)
	sort.Slice(out, func(i, j int) bool {
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	return out, nil
}

// discoverLocalFallbackImages scans local import storage on fallbackNodes and
// withdraws local images from sharedOKNodes, which can use the shared storage.
func (s *Service) discoverLocalFallbackImages(fallbackNodes, sharedOKNodes []proxmox.Node, storageItems []proxmox.NodeStorage) ([]CloudInitImage, error) {
	scans := make([]localStorageScan, 0)
	for _, node := range fallbackNodes {
		storageIDs := make([]string, 0)
		for _, item := range storageItems {
			if item.CredentialID == node.CredentialID && strings.EqualFold(strings.TrimSpace(item.NodeName), strings.TrimSpace(node.NodeName)) && localImportStorage(item) {
				storageIDs = append(storageIDs, strings.TrimSpace(item.StorageID))
			}
		}
		if len(storageIDs) == 0 {
			continue
		}
		cred, err := s.proxmoxCredentials.GetCredentialWithSecrets(node.CredentialID)
		if err != nil {
			continue
		}
		for _, storageID := range storageIDs {
			content, err := s.proxmoxCredentials.ListStorageContent(cred, node.NodeName, storageID, defaultCloudImageContentType)
			if err != nil {
				// Leave this storage's locations as they were.
				continue
			}
			scans = append(scans, localStorageScan{CredentialID: node.CredentialID, NodeName: node.NodeName, StorageID: storageID, Content: content})
		}
	}
	return s.recordLocalImageScans(scans, sharedOKNodes)
}

func (s *Service) recordLocalImageScans(scans []localStorageScan, sharedOKNodes []proxmox.Node) ([]CloudInitImage, error) {
	type seenLocation struct {
		ImageID int64
		Size    int64
	}
	seen := make([][]seenLocation, len(scans))
	for i, scan := range scans {
		for _, item := range scan.Content {
			volID := strings.TrimSpace(item.VolID)
			if !isSupportedCloudImageVolID(volID) {
				continue
			}
			meta := inferCloudImageMetadata(proxmoxStorageFilename(volID))
			image, err := s.CreateImage(CreateCloudInitImageRequest{
				Name:             localImageName(meta.Name, scan.StorageID),
				ImagePath:        volID,
				OSType:           meta.OSType,
				Description:      fmt.Sprintf("Local fallback image on Proxmox %s storage; usable only on nodes that hold it", scan.StorageID),
				SSHUser:          meta.SSHUser,
				DefaultCPU:       meta.DefaultCPU,
				DefaultMemoryMB:  meta.DefaultMemoryMB,
				DefaultDiskGB:    meta.DefaultDiskGB,
				SourcePath:       volID,
				DetectedNodeName: scan.NodeName,
			})
			if err != nil {
				return nil, fmt.Errorf("record local cloud image %s on node %s: %w", volID, scan.NodeName, err)
			}
			seen[i] = append(seen[i], seenLocation{ImageID: image.ID, Size: item.Size})
		}
	}

	tx, err := s.db.Begin()
	if err != nil {
		return nil, fmt.Errorf("begin local cloud image reconciliation: %w", err)
	}
	defer tx.Rollback()
	for i, scan := range scans {
		if _, err := tx.Exec(
			`UPDATE vps_cloud_image_locations SET available = FALSE WHERE credential_id = $1 AND LOWER(node_name) = LOWER($2) AND storage_id = $3`,
			scan.CredentialID, scan.NodeName, scan.StorageID,
		); err != nil {
			return nil, fmt.Errorf("reset local cloud image locations: %w", err)
		}
		for _, location := range seen[i] {
			if _, err := tx.Exec(`UPDATE vps_cloud_init_images SET placement = $2 WHERE id = $1`, location.ImageID, imagePlacementLocal); err != nil {
				return nil, fmt.Errorf("mark cloud image as local: %w", err)
			}
			if _, err := tx.Exec(
				`INSERT INTO vps_cloud_image_locations (image_id, credential_id, node_name, storage_id, size_bytes, available, last_seen_at)
				 VALUES ($1, $2, $3, $4, $5, TRUE, NOW())
				 ON CONFLICT (image_id, credential_id, node_name) DO UPDATE SET storage_id = EXCLUDED.storage_id, size_bytes = EXCLUDED.size_bytes, available = TRUE, last_seen_at = NOW()`,
				location.ImageID, scan.CredentialID, scan.NodeName, scan.StorageID, location.Size,
			); err != nil {
				return nil, fmt.Errorf("record local cloud image location: %w", err)
			}
		}
	}
	for _, node := range sharedOKNodes {
		if _, err := tx.Exec(
			`UPDATE vps_cloud_image_locations SET available = FALSE WHERE credential_id = $1 AND LOWER(node_name) = LOWER($2)`,
			node.CredentialID, node.NodeName,
		); err != nil {
			return nil, fmt.Errorf("withdraw local cloud images from nodes with shared storage: %w", err)
		}
	}
	if err := refreshLocalImageAvailability(tx); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit local cloud image reconciliation: %w", err)
	}

	rows, err := s.db.Query(`SELECT id, name, image_path, os_type, description, is_default, ssh_user, default_cpu, default_memory_mb, default_disk_gb, source_path, detected_node_name, distribution, version, architecture, display_name, logo_key, available, last_seen_at, created_at, updated_at FROM vps_cloud_init_images WHERE placement = $1 AND available = TRUE`, imagePlacementLocal)
	if err != nil {
		return nil, fmt.Errorf("list local cloud images: %w", err)
	}
	defer rows.Close()
	out := make([]CloudInitImage, 0)
	for rows.Next() {
		var image CloudInitImage
		if err := scanCloudInitImage(rows, &image); err != nil {
			return nil, err
		}
		image.Placement = imagePlacementLocal
		out = append(out, image)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	for i := range out {
		nodes, err := s.availableLocalImageNodes(out[i].ID)
		if err != nil {
			return nil, err
		}
		out[i].LocalNodes = nodes
	}
	return out, nil
}

func (s *Service) availableLocalImageNodes(imageID int64) ([]ImageNodeRef, error) {
	rows, err := s.db.Query(`SELECT credential_id, node_name FROM vps_cloud_image_locations WHERE image_id = $1 AND available = TRUE ORDER BY node_name`, imageID)
	if err != nil {
		return nil, fmt.Errorf("load local cloud image nodes: %w", err)
	}
	defer rows.Close()
	out := make([]ImageNodeRef, 0)
	for rows.Next() {
		var node ImageNodeRef
		if err := rows.Scan(&node.CredentialID, &node.NodeName); err != nil {
			return nil, fmt.Errorf("read local cloud image node: %w", err)
		}
		out = append(out, node)
	}
	return out, rows.Err()
}

type sqlExecer interface {
	Exec(query string, args ...any) (sql.Result, error)
}

// refreshLocalImageAvailability makes a local image available exactly when at
// least one node still holds it.
func refreshLocalImageAvailability(db sqlExecer) error {
	if _, err := db.Exec(
		`UPDATE vps_cloud_init_images AS image
		    SET available = EXISTS (SELECT 1 FROM vps_cloud_image_locations AS location WHERE location.image_id = image.id AND location.available),
		        is_default = image.is_default AND EXISTS (SELECT 1 FROM vps_cloud_image_locations AS location WHERE location.image_id = image.id AND location.available),
		        updated_at = NOW()
		  WHERE image.placement = $1`,
		imagePlacementLocal,
	); err != nil {
		return fmt.Errorf("refresh local cloud image availability: %w", err)
	}
	return nil
}

// localImageLocations returns the nodes holding image, keyed by imageNodeKey.
// isLocal is false for shared images, which are not limited to particular nodes.
func (s *Service) localImageLocations(image CloudInitImage) (map[string]localImageLocation, bool, error) {
	var imageID int64
	var placement string
	var err error
	if image.ID > 0 {
		err = s.db.QueryRow(`SELECT id, placement FROM vps_cloud_init_images WHERE id = $1`, image.ID).Scan(&imageID, &placement)
	} else {
		err = s.db.QueryRow(`SELECT id, placement FROM vps_cloud_init_images WHERE image_path = $1`, strings.TrimSpace(image.ImagePath)).Scan(&imageID, &placement)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("load cloud image placement: %w", err)
	}
	if placement != imagePlacementLocal {
		return nil, false, nil
	}
	rows, err := s.db.Query(`SELECT credential_id, node_name, storage_id FROM vps_cloud_image_locations WHERE image_id = $1 AND available = TRUE`, imageID)
	if err != nil {
		return nil, true, fmt.Errorf("load local cloud image locations: %w", err)
	}
	defer rows.Close()
	out := make(map[string]localImageLocation)
	for rows.Next() {
		var location localImageLocation
		if err := rows.Scan(&location.CredentialID, &location.NodeName, &location.StorageID); err != nil {
			return nil, true, fmt.Errorf("read local cloud image location: %w", err)
		}
		out[imageNodeKey(location.CredentialID, location.NodeName)] = location
	}
	if err := rows.Err(); err != nil {
		return nil, true, fmt.Errorf("read local cloud image locations: %w", err)
	}
	return out, true, nil
}

// verifyLocalImageOnNode checks live that the chosen node still holds the
// local image. If it is gone, the location is withdrawn so it is not offered again.
func (s *Service) verifyLocalImageOnNode(imagePath string, location localImageLocation) error {
	cred, err := s.proxmoxCredentials.GetCredentialWithSecrets(location.CredentialID)
	if err != nil {
		return fmt.Errorf("load proxmox credentials: %w", err)
	}
	content, err := s.proxmoxCredentials.ListStorageContent(cred, location.NodeName, location.StorageID, defaultCloudImageContentType)
	if err != nil {
		return fmt.Errorf("verify local cloud image on node %s: %w", location.NodeName, err)
	}
	for _, item := range content {
		if strings.EqualFold(strings.TrimSpace(item.VolID), strings.TrimSpace(imagePath)) {
			return nil
		}
	}
	tx, err := s.db.Begin()
	if err == nil {
		defer tx.Rollback()
		_, execErr := tx.Exec(
			`UPDATE vps_cloud_image_locations SET available = FALSE
			  WHERE credential_id = $1 AND LOWER(node_name) = LOWER($2)
			    AND image_id IN (SELECT id FROM vps_cloud_init_images WHERE image_path = $3)`,
			location.CredentialID, location.NodeName, strings.TrimSpace(imagePath),
		)
		if execErr == nil && refreshLocalImageAvailability(tx) == nil {
			_ = tx.Commit()
		}
	}
	return fmt.Errorf("local cloud image %s is no longer on node %s; run image discovery again and select another image", imagePath, location.NodeName)
}
