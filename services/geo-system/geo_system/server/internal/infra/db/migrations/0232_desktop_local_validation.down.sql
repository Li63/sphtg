ALTER TABLE `desktop_login_sessions`
  DROP INDEX `uk_desktop_active_target`,
  DROP COLUMN `active_target_account_id`,
  DROP COLUMN `local_validated_at`,
  DROP COLUMN `local_validation_account`,
  DROP COLUMN `local_validation_digest`,
  DROP COLUMN `validation_source`,
  MODIFY COLUMN `locked_egress` VARCHAR(20) NOT NULL DEFAULT 'unknown'
    COMMENT 'immutable desktop browser and validation route: direct/proxy',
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
