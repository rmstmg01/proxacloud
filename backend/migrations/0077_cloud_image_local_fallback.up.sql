-- Local cloud images are a fallback for Proxmox nodes that cannot reach the
-- shared cloud-images NFS storage. A local volume ID such as
-- local:import/ubuntu-24.04.img is the same string on every node, so the
-- catalog keeps one row per volume ID and this table records which nodes hold it.
ALTER TABLE vps_cloud_init_images
    ADD COLUMN IF NOT EXISTS placement TEXT NOT NULL DEFAULT 'shared';

CREATE TABLE IF NOT EXISTS vps_cloud_image_locations (
    image_id      BIGINT NOT NULL REFERENCES vps_cloud_init_images(id) ON DELETE CASCADE,
    credential_id BIGINT NOT NULL,
    node_name     TEXT NOT NULL,
    storage_id    TEXT NOT NULL,
    size_bytes    BIGINT NOT NULL DEFAULT 0,
    available     BOOLEAN NOT NULL DEFAULT TRUE,
    last_seen_at  TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (image_id, credential_id, node_name)
);

CREATE INDEX IF NOT EXISTS vps_cloud_image_locations_node_idx
    ON vps_cloud_image_locations (credential_id, node_name, storage_id);
