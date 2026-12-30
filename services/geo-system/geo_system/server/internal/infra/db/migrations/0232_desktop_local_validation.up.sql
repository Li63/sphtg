-- 0232 · Desktop third-party traffic and credential validation are local-only.
ALTER TABLE `desktop_login_sessions`
  DROP INDEX `uk_desktop_active_target`,
  DROP COLUMN `active_target_account_id`,
  MODIFY COLUMN `locked_egress` VARCHAR(20) NOT NULL DEFAULT 'unknown'
    COMMENT 'desktop platform route: local; direct/proxy are legacy audit values',
  ADD COLUMN `validation_source` VARCHAR(16) NOT NULL DEFAULT 'cloud'
    COMMENT 'credential validation source: local/cloud(legacy)' AFTER `validation_attempts`,
  ADD COLUMN `local_validation_digest` CHAR(64) NOT NULL DEFAULT ''
    COMMENT 'server-verified digest of local validation evidence' AFTER `validation_source`,
  ADD COLUMN `local_validation_account` VARCHAR(120) NOT NULL DEFAULT ''
    COMMENT 'optional account display name observed locally' AFTER `local_validation_digest`,
  ADD COLUMN `local_validated_at` TIMESTAMP(3) NULL DEFAULT NULL
    COMMENT 'local Chrome validation time' AFTER `local_validation_account`,
  ADD COLUMN `active_target_account_id` BIGINT UNSIGNED
    GENERATED ALWAYS AS (
      CASE
        WHEN `mode` IN ('relogin', 'open', 'check')
          AND `target_account_id` > 0
          AND `status` IN ('waiting_credentials', 'uploaded', 'validating', 'confirmation_required')
        THEN `target_account_id`
        ELSE NULL
      END
    ) STORED,
  ADD UNIQUE KEY `uk_desktop_active_target` (`active_target_account_id`);
