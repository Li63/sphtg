-- 0201 · A desktop authenticated browser occupies the same account lease as a
-- relogin. The generated-column unique key makes this invariant durable across
-- application instances.
ALTER TABLE `desktop_login_sessions`
  DROP INDEX `uk_desktop_active_target`,
  DROP COLUMN `active_target_account_id`,
  MODIFY COLUMN `mode` VARCHAR(20) NOT NULL COMMENT 'create/relogin/open',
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
