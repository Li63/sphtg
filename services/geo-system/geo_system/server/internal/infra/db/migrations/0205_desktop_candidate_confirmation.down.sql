DELETE FROM `desktop_egress_tokens`
WHERE `session_id` IN (
  SELECT `id` FROM `desktop_login_sessions` WHERE `status` = 'confirmation_required'
);

UPDATE `desktop_login_sessions`
SET
  `status` = 'failed',
  `candidate_cipher` = '',
  `candidate_digest` = '',
  `platform_subject_hash` = '',
  `validation_worker_id` = '',
  `error_code` = 'confirmation_cancelled_by_rollback',
  `error_message` = '数据库回滚已取消待人工确认的登录态',
  `updated_at` = CURRENT_TIMESTAMP(3)
WHERE `status` = 'confirmation_required';

ALTER TABLE `desktop_login_sessions`
  DROP INDEX `uk_desktop_active_target`,
  DROP COLUMN `active_target_account_id`,
  DROP COLUMN `confirmation_supported`,
  DROP COLUMN `confirmation_source`,
  DROP COLUMN `confirmed_at`,
  DROP COLUMN `confirmation_required_at`,
  ADD COLUMN `active_target_account_id` BIGINT UNSIGNED
    GENERATED ALWAYS AS (
      CASE
        WHEN `mode` IN ('relogin', 'open')
          AND `target_account_id` > 0
          AND `status` IN ('waiting_credentials', 'uploaded', 'validating')
        THEN `target_account_id`
        ELSE NULL
      END
    ) STORED,
  ADD UNIQUE KEY `uk_desktop_active_target` (`active_target_account_id`);
