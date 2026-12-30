DROP TABLE IF EXISTS `desktop_egress_tokens`;

ALTER TABLE `desktop_login_sessions`
  DROP COLUMN `route_source`,
  DROP COLUMN `locked_proxy_id`,
  DROP COLUMN `locked_egress`;

ALTER TABLE `platform_accounts`
  DROP COLUMN `credential_egress_verified_at`,
  DROP COLUMN `credential_proxy_id`,
  DROP COLUMN `credential_egress_mode`;
