DROP TABLE IF EXISTS vps_cloud_image_locations;
-- VPS rows may still reference local images, so hide them rather than delete.
UPDATE vps_cloud_init_images SET available = FALSE, is_default = FALSE, updated_at = NOW() WHERE placement = 'local';
ALTER TABLE vps_cloud_init_images DROP COLUMN IF EXISTS placement;
