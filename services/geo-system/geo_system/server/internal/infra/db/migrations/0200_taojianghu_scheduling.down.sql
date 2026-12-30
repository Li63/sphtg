ALTER TABLE `publish_records`
  DROP INDEX `idx_selfmedia_schedule`,
  DROP COLUMN `scheduled_at`;

ALTER TABLE `platform_accounts`
  DROP COLUMN `last_submit_started_at`;
