ALTER TABLE `metric_login_sessions`
  DROP COLUMN `manual_confirm`,
  DROP COLUMN `debug_rule_status`,
  DROP COLUMN `debug_url`,
  DROP COLUMN `debug_screenshot`,
  DROP COLUMN `debug_enabled`;
