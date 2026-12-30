ALTER TABLE `metric_login_sessions`
  DROP INDEX `uk_metric_active_target_account`,
  DROP COLUMN `active_target_account_id`,
  DROP COLUMN `target_account_id`;
