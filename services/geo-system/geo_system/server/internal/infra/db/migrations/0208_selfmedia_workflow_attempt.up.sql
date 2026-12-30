-- Compatibility migration retained after the self-media workflow code rollback.
-- Existing installations may already be at schema version 208/209, so this
-- migration must remain available to the migration engine.
ALTER TABLE `publish_records`
  ADD COLUMN `attempt_id` VARCHAR(64) NOT NULL DEFAULT '' AFTER `status`,
  ADD COLUMN `workflow_version` VARCHAR(80) NOT NULL DEFAULT '1.0.0' AFTER `attempt_id`;

ALTER TABLE `publish_records` DROP KEY `uk_pub_active_slot`;
ALTER TABLE `publish_records` DROP COLUMN `active_slot`;

ALTER TABLE `publish_records`
  ADD COLUMN `active_slot` VARCHAR(220)
    GENERATED ALWAYS AS (
      CASE WHEN `status` IN ('pending','running','success','unknown')
           THEN CONCAT(`tenant_id`, ':', `article_id`, ':', `platform_code`, ':', `account_id`, ':',
                       COALESCE(CASE WHEN JSON_VALID(`extra`)
                                     THEN JSON_UNQUOTE(JSON_EXTRACT(`extra`, '$.resource_id')) END, ''))
           ELSE NULL END) STORED;

ALTER TABLE `publish_records` ADD UNIQUE KEY `uk_pub_active_slot` (`active_slot`);
