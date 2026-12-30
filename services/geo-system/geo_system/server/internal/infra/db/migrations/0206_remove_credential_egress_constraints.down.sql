-- Structural rollback only. Removed historical route values cannot be
-- reconstructed and therefore return with neutral defaults.
ALTER TABLE `platform_accounts`
  ADD COLUMN `credential_egress_mode` VARCHAR(20) NOT NULL DEFAULT 'unknown'
    COMMENT 'unknown/direct/proxy; actual egress used to obtain current credential' AFTER `bundle_schema_version`,
  ADD COLUMN `credential_proxy_id` BIGINT UNSIGNED NOT NULL DEFAULT 0
    COMMENT 'proxy_pool id used to obtain current credential; never a proxy URL' AFTER `credential_egress_mode`,
  ADD COLUMN `credential_egress_verified_at` TIMESTAMP NULL DEFAULT NULL
    COMMENT 'time current credential was verified on its recorded egress' AFTER `credential_proxy_id`;

ALTER TABLE `desktop_login_sessions`
  ADD COLUMN `validation_egress` VARCHAR(20) NOT NULL DEFAULT ''
    COMMENT 'direct/proxy only; never stores proxy URL' AFTER `validation_attempts`,
  ADD COLUMN `validation_proxy_id` BIGINT UNSIGNED NOT NULL DEFAULT 0 AFTER `validation_egress`,
  ADD COLUMN `route_source` VARCHAR(20) NOT NULL DEFAULT ''
    COMMENT 'new/existing/migration; never stores proxy URL' AFTER `locked_proxy_id`;
