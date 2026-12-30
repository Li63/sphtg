DROP INDEX `idx_org_dashboard_share_token` ON `organizations`;
ALTER TABLE `organizations`
  DROP COLUMN `dashboard_share_token`,
  DROP COLUMN `dashboard_fake_ratio`,
  DROP COLUMN `dashboard_enabled`;
