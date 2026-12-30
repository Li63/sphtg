ALTER TABLE `publish_records` DROP KEY `uk_pub_active_slot`;
ALTER TABLE `publish_records` DROP COLUMN `active_slot`;

ALTER TABLE `publish_records`
  ADD COLUMN `active_slot` VARCHAR(220)
    GENERATED ALWAYS AS (
      CASE WHEN `status` IN ('pending','running','success')
           THEN CONCAT(`tenant_id`, ':', `article_id`, ':', `platform_code`, ':', `account_id`, ':',
                       COALESCE(CASE WHEN JSON_VALID(`extra`)
                                     THEN JSON_UNQUOTE(JSON_EXTRACT(`extra`, '$.resource_id')) END, ''))
           ELSE NULL END) STORED;

ALTER TABLE `publish_records` ADD UNIQUE KEY `uk_pub_active_slot` (`active_slot`);

ALTER TABLE `publish_records`
  DROP COLUMN `workflow_version`,
  DROP COLUMN `attempt_id`;
