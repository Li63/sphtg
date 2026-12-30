-- Retain uploaded desktop credentials while the owning user decides whether
-- to accept them after cloud validation cannot establish health.
ALTER TABLE `desktop_login_sessions`
  DROP INDEX `uk_desktop_active_target`,
  DROP COLUMN `active_target_account_id`,
  ADD COLUMN `confirmation_required_at` TIMESTAMP NULL DEFAULT NULL AFTER `validated_at`,
  ADD COLUMN `confirmed_at` TIMESTAMP NULL DEFAULT NULL AFTER `confirmation_required_at`,
  ADD COLUMN `confirmation_source` VARCHAR(20) NOT NULL DEFAULT '' AFTER `confirmed_at`,
  ADD COLUMN `confirmation_supported` TINYINT(1) NOT NULL DEFAULT 0 AFTER `confirmation_source`,
  ADD COLUMN `active_target_account_id` BIGINT UNSIGNED
    GENERATED ALWAYS AS (
      CASE
        WHEN `mode` IN ('relogin', 'open')
          AND `target_account_id` > 0
          AND `status` IN ('waiting_credentials', 'uploaded', 'validating', 'confirmation_required')
        THEN `target_account_id`
        ELSE NULL
      END
    ) STORED,
  ADD UNIQUE KEY `uk_desktop_active_target` (`active_target_account_id`);
