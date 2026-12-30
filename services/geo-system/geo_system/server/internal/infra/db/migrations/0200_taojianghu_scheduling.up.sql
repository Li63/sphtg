ALTER TABLE `publish_records`
  ADD COLUMN `scheduled_at` DATETIME(3) NULL DEFAULT NULL AFTER `published_at`,
  ADD KEY `idx_selfmedia_schedule` (`platform_code`, `status`, `scheduled_at`, `id`);

ALTER TABLE `platform_accounts`
  ADD COLUMN `last_submit_started_at` DATETIME(3) NULL DEFAULT NULL AFTER `last_check_note`;

-- 老的排队任务立即成为可执行任务；运行时仍会按账号锁和最终提交冷却重新校准。
UPDATE `publish_records`
SET `scheduled_at` = `created_at`
WHERE `platform_code` = 'taojianghu'
  AND `status` = 'pending'
  AND `scheduled_at` IS NULL;

-- 已成功或已经写过最终提交闩锁的记录都可能占用了平台额度，取最近时间回填账号冷却锚点。
UPDATE `platform_accounts` AS pa
JOIN (
  SELECT
    `account_id`,
    MAX(COALESCE(`published_at`, `updated_at`)) AS `last_submit_started_at`
  FROM `publish_records`
  WHERE `platform_code` = 'taojianghu'
    AND (
      `status` = 'success'
      OR COALESCE(JSON_UNQUOTE(JSON_EXTRACT(`extra`, '$.submit_state')), '') = 'final_submit_started'
    )
  GROUP BY `account_id`
) AS recent ON recent.`account_id` = pa.`id`
SET pa.`last_submit_started_at` = recent.`last_submit_started_at`
WHERE pa.`platform_code` = 'taojianghu';
