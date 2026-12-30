ALTER TABLE `tenant_station_group`
  DROP KEY `idx_tenant_active`,
  DROP COLUMN `sync_error`,
  DROP COLUMN `sync_status`;
