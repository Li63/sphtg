-- 0203 · Desktop login egress lease and one-time tunnel tickets.
ALTER TABLE `platform_accounts`
  ADD COLUMN `credential_egress_mode` VARCHAR(20) NOT NULL DEFAULT 'unknown'
    COMMENT 'unknown/direct/proxy; actual egress used to obtain current credential' AFTER `bundle_schema_version`,
  ADD COLUMN `credential_proxy_id` BIGINT UNSIGNED NOT NULL DEFAULT 0
    COMMENT 'proxy_pool id used to obtain current credential; never a proxy URL' AFTER `credential_egress_mode`,
  ADD COLUMN `credential_egress_verified_at` TIMESTAMP NULL DEFAULT NULL
    COMMENT 'time current credential was verified on its recorded egress' AFTER `credential_proxy_id`;

ALTER TABLE `desktop_login_sessions`
  ADD COLUMN `locked_egress` VARCHAR(20) NOT NULL DEFAULT 'unknown'
    COMMENT 'immutable desktop browser and validation route: direct/proxy' AFTER `validation_proxy_id`,
  ADD COLUMN `locked_proxy_id` BIGINT UNSIGNED NOT NULL DEFAULT 0
    COMMENT 'immutable proxy_pool id for this session; never a proxy URL' AFTER `locked_egress`,
  ADD COLUMN `route_source` VARCHAR(20) NOT NULL DEFAULT ''
    COMMENT 'existing/inferred/new/migration/direct' AFTER `locked_proxy_id`;

CREATE TABLE `desktop_egress_tokens` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `token_hash` CHAR(64) NOT NULL,
  `session_id` CHAR(36) NOT NULL,
  `tenant_id` BIGINT UNSIGNED NOT NULL,
  `user_id` BIGINT UNSIGNED NOT NULL,
  `device_id` CHAR(36) NOT NULL,
  `expires_at` TIMESTAMP(3) NOT NULL,
  `used_at` TIMESTAMP(3) NULL DEFAULT NULL,
  `created_at` TIMESTAMP(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  PRIMARY KEY (`id`),
  UNIQUE KEY `uk_desktop_egress_token_hash` (`token_hash`),
  KEY `idx_desktop_egress_token_session` (`session_id`, `expires_at`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci
  COMMENT='single-use short-lived desktop egress tunnel tickets';
