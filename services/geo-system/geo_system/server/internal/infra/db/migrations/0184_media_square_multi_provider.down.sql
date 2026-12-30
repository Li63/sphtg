-- 回滚只在仍为单平台时安全；多平台数据无法无损降级为单凭证模型。
SET @default_meiti_provider_id := (SELECT `id` FROM `meiti_providers` ORDER BY `id` LIMIT 1);

ALTER TABLE `publish_records` DROP KEY `uk_pub_active_slot`;
ALTER TABLE `publish_records`
  MODIFY COLUMN `active_slot` VARCHAR(180)
    GENERATED ALWAYS AS (
      CASE WHEN `status` IN ('pending','running','success')
           THEN CONCAT(`tenant_id`, ':', `article_id`, ':', `platform_code`, ':', `account_id`, ':',
                       COALESCE(CASE WHEN JSON_VALID(`extra`)
                                     THEN JSON_UNQUOTE(JSON_EXTRACT(`extra`, '$.resource_id')) END, ''))
           ELSE NULL END) STORED;
ALTER TABLE `publish_records` ADD UNIQUE KEY `uk_pub_active_slot` (`active_slot`);

DELETE FROM `meiti_resources` WHERE `provider_id` <> @default_meiti_provider_id;
ALTER TABLE `meiti_resources`
  DROP INDEX `uk_provider_model_resource`,
  DROP INDEX `idx_provider_model_status`,
  DROP COLUMN `provider_id`,
  ADD UNIQUE KEY `uk_model_resource` (`model_id`, `resource_id`);

ALTER TABLE `meiti_sync_log` DROP INDEX `idx_meiti_sync_provider`, DROP COLUMN `provider_id`;
ALTER TABLE `meiti_node_callback_outbox` DROP COLUMN `provider_id`;

DELETE FROM `meiti_providers` WHERE `id` <> @default_meiti_provider_id;
ALTER TABLE `meiti_providers`
  DROP INDEX `uk_meiti_provider_name`,
  DROP INDEX `idx_meiti_provider_enabled_sort`,
  DROP COLUMN `name`,
  DROP COLUMN `logo_url`,
  DROP COLUMN `enabled`,
  DROP COLUMN `sort_order`;
RENAME TABLE `meiti_providers` TO `meiti_credentials`;
