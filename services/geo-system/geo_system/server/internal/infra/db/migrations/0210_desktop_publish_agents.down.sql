ALTER TABLE `desktop_devices` DROP KEY `uk_desktop_active_tenant`;
ALTER TABLE `desktop_devices` DROP COLUMN `active_tenant_id`;

DROP TABLE IF EXISTS `desktop_publish_events`;
DROP TABLE IF EXISTS `desktop_publish_leases`;

ALTER TABLE `publish_records` DROP INDEX `idx_publish_desktop_claim`;
ALTER TABLE `publish_records`
  DROP COLUMN `final_submit_started_at`,
  DROP COLUMN `manual_intervention_at`,
  DROP COLUMN `last_heartbeat_at`,
  DROP COLUMN `event_sequence`,
  DROP COLUMN `progress_percent`,
  DROP COLUMN `control_mode`,
  DROP COLUMN `current_step`,
  DROP COLUMN `current_agent`,
  DROP COLUMN `device_id`,
  DROP COLUMN `executor_revision`,
  DROP COLUMN `execution_channel`;
