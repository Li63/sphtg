ALTER TABLE `meiti_providers`
  ADD COLUMN `protocol` VARCHAR(32) NOT NULL DEFAULT '' AFTER `base_url`,
  ADD COLUMN `app_secret_cipher` MEDIUMTEXT NULL AFTER `app_key_cipher`;

UPDATE `meiti_providers` SET `app_secret_cipher` = '' WHERE `app_secret_cipher` IS NULL;

ALTER TABLE `meiti_providers` MODIFY COLUMN `app_secret_cipher` MEDIUMTEXT NOT NULL;

-- 恢复 0184 的 provider_id 维度并补充 model_id 维度，避免多平台或同平台新闻/自媒体相同 resource_id 冲突。
ALTER TABLE `publish_records` DROP KEY `uk_pub_active_slot`;
ALTER TABLE `publish_records` DROP COLUMN `active_slot`;
ALTER TABLE `publish_records`
  ADD COLUMN `active_slot` VARCHAR(220)
    GENERATED ALWAYS AS (
      CASE WHEN `status` IN ('pending','running','success','unknown')
           THEN CONCAT(`tenant_id`, ':', `article_id`, ':', `platform_code`, ':', `account_id`, ':',
                       COALESCE(CASE WHEN JSON_VALID(`extra`)
                                     THEN JSON_UNQUOTE(JSON_EXTRACT(`extra`, '$.provider_id')) END, ''), ':',
                       COALESCE(CASE WHEN JSON_VALID(`extra`)
                                     THEN JSON_UNQUOTE(JSON_EXTRACT(`extra`, '$.model_id')) END, ''), ':',
                       COALESCE(CASE WHEN JSON_VALID(`extra`)
                                     THEN JSON_UNQUOTE(JSON_EXTRACT(`extra`, '$.resource_id')) END, ''))
           ELSE NULL END) STORED;
ALTER TABLE `publish_records` ADD UNIQUE KEY `uk_pub_active_slot` (`active_slot`);
