-- 媒体广场从单一上游升级为同协议多平台。
-- 旧凭证、资源、订单和自动任务统一归到迁移生成的“默认平台”。

RENAME TABLE `meiti_credentials` TO `meiti_providers`;

ALTER TABLE `meiti_providers`
  ADD COLUMN `name` VARCHAR(80) NOT NULL DEFAULT '默认平台' AFTER `id`,
  ADD COLUMN `logo_url` VARCHAR(500) NOT NULL DEFAULT '' AFTER `name`,
  ADD COLUMN `enabled` TINYINT NOT NULL DEFAULT 0 AFTER `logo_url`,
  ADD COLUMN `sort_order` INT NOT NULL DEFAULT 0 AFTER `enabled`,
  ADD UNIQUE KEY `uk_meiti_provider_name` (`name`),
  ADD KEY `idx_meiti_provider_enabled_sort` (`enabled`, `sort_order`, `id`);

-- 已有且凭证完整的平台保持可用；历史空配置不能绕过“凭证完整才允许启用”的门禁。
UPDATE `meiti_providers`
SET `enabled` = IF(TRIM(`app_key_cipher`) <> '' AND TRIM(`base_url`) <> '', 1, 0);

-- 全新安装可能没有旧凭证行，也必须有一个兼容旧配置/旧订单的默认平台。
INSERT INTO `meiti_providers`
  (`name`, `logo_url`, `enabled`, `sort_order`, `app_key_cipher`, `base_url`, `exclude_keywords`, `created_at`, `updated_at`)
SELECT '默认平台', '', 0, 0, '', '', '', NOW(), NOW()
WHERE NOT EXISTS (SELECT 1 FROM `meiti_providers`);

SET @default_meiti_provider_id := (SELECT `id` FROM `meiti_providers` ORDER BY `id` LIMIT 1);

ALTER TABLE `meiti_resources`
  DROP INDEX `uk_model_resource`,
  ADD COLUMN `provider_id` BIGINT NOT NULL DEFAULT 0 AFTER `id`;
UPDATE `meiti_resources` SET `provider_id` = @default_meiti_provider_id WHERE `provider_id` = 0;
ALTER TABLE `meiti_resources`
  ADD UNIQUE KEY `uk_provider_model_resource` (`provider_id`, `model_id`, `resource_id`),
  ADD KEY `idx_provider_model_status` (`provider_id`, `model_id`, `status`);

ALTER TABLE `meiti_sync_log`
  ADD COLUMN `provider_id` BIGINT NOT NULL DEFAULT 0 AFTER `id`;
UPDATE `meiti_sync_log` SET `provider_id` = @default_meiti_provider_id WHERE `provider_id` = 0;
ALTER TABLE `meiti_sync_log`
  ADD KEY `idx_meiti_sync_provider` (`provider_id`, `started_at`);

ALTER TABLE `meiti_node_callback_outbox`
  ADD COLUMN `provider_id` BIGINT NOT NULL DEFAULT 0 AFTER `id`;
UPDATE `meiti_node_callback_outbox` SET `provider_id` = @default_meiti_provider_id WHERE `provider_id` = 0;

-- 仅给当前协议订单(model_id 已存在)补平台快照；更早的旧供应商遗留单继续保持原样只读。
UPDATE `publish_records`
SET `extra` = JSON_SET(
  COALESCE(`extra`, JSON_OBJECT()),
  '$.provider_id', @default_meiti_provider_id,
  '$.provider_name', '默认平台'
)
WHERE `platform_code` = 'meiti'
  AND JSON_EXTRACT(`extra`, '$.model_id') IS NOT NULL
  AND JSON_EXTRACT(`extra`, '$.provider_id') IS NULL;

-- 媒体广场活跃槽加入 provider_id，避免不同平台相同 resource_id 被误判重复。
ALTER TABLE `publish_records` DROP KEY `uk_pub_active_slot`;
ALTER TABLE `publish_records`
  MODIFY COLUMN `active_slot` VARCHAR(220)
    GENERATED ALWAYS AS (
      CASE WHEN `status` IN ('pending','running','success')
           THEN CONCAT(`tenant_id`, ':', `article_id`, ':', `platform_code`, ':', `account_id`, ':',
                       COALESCE(CASE WHEN JSON_VALID(`extra`)
                                     THEN JSON_UNQUOTE(JSON_EXTRACT(`extra`, '$.provider_id')) END, ''), ':',
                       COALESCE(CASE WHEN JSON_VALID(`extra`)
                                     THEN JSON_UNQUOTE(JSON_EXTRACT(`extra`, '$.resource_id')) END, ''))
           ELSE NULL END) STORED;
ALTER TABLE `publish_records` ADD UNIQUE KEY `uk_pub_active_slot` (`active_slot`);
