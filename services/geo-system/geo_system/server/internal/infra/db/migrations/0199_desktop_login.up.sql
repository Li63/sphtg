-- 0199 · Windows desktop local-login handoff. Device/session rows are deployment-local
-- security state and are intentionally excluded from tenant migration bundles.
ALTER TABLE `platform_accounts`
  ADD COLUMN `credential_version` BIGINT UNSIGNED NOT NULL DEFAULT 0
    COMMENT 'optimistic-lock version for credential replacement' AFTER `cookies_cipher`,
  ADD COLUMN `platform_subject_hash` CHAR(64) NOT NULL DEFAULT ''
    COMMENT 'stable third-party subject hash; prevents account-switch relogin' AFTER `credential_version`,
  ADD COLUMN `bundle_schema_version` INT NOT NULL DEFAULT 1
    COMMENT '1=legacy no-AAD bundle; 2=AAD-bound Bundle v2' AFTER `platform_subject_hash`;

ALTER TABLE `selfmedia_login_sessions`
  ADD COLUMN `expected_credential_version` BIGINT UNSIGNED NOT NULL DEFAULT 0
    COMMENT 'platform_accounts credential_version snapshot' AFTER `target_account_id`;

ALTER TABLE `metric_login_sessions`
  ADD COLUMN `expected_credential_version` BIGINT UNSIGNED NOT NULL DEFAULT 0
    COMMENT 'platform_accounts credential_version snapshot' AFTER `target_account_id`;

CREATE TABLE `desktop_devices` (
  `id` CHAR(36) NOT NULL,
  `tenant_id` BIGINT UNSIGNED NOT NULL,
  `user_id` BIGINT UNSIGNED NOT NULL,
  `name` VARCHAR(120) NOT NULL,
  `os` VARCHAR(40) NOT NULL DEFAULT '',
  `client_version` VARCHAR(40) NOT NULL DEFAULT '',
  `public_key` VARBINARY(32) NOT NULL COMMENT 'Ed25519 public key',
  `access_token_hash` CHAR(64) NOT NULL,
  `access_expires_at` TIMESTAMP NOT NULL,
  `refresh_token_hash` CHAR(64) NOT NULL,
  `refresh_expires_at` TIMESTAMP NOT NULL,
  `user_session_version` BIGINT UNSIGNED NOT NULL DEFAULT 0,
  `revoked_at` TIMESTAMP NULL DEFAULT NULL,
  `last_seen_at` TIMESTAMP NULL DEFAULT NULL,
  `last_seen_ip` VARCHAR(45) NOT NULL DEFAULT '',
  `created_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  `updated_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
  PRIMARY KEY (`id`),
  UNIQUE KEY `uk_desktop_access_token` (`access_token_hash`),
  UNIQUE KEY `uk_desktop_refresh_token` (`refresh_token_hash`),
  KEY `idx_desktop_device_user` (`tenant_id`, `user_id`, `revoked_at`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci
  COMMENT='desktop installations and hashed device tokens';

CREATE TABLE `desktop_login_sessions` (
  `id` CHAR(36) NOT NULL,
  `tenant_id` BIGINT UNSIGNED NOT NULL,
  `user_id` BIGINT UNSIGNED NOT NULL,
  `device_id` CHAR(36) NOT NULL,
  `client_request_id` CHAR(36) NOT NULL,
  `kind` VARCHAR(20) NOT NULL COMMENT 'selfmedia/metric',
  `platform_code` VARCHAR(40) NOT NULL,
  `mode` VARCHAR(20) NOT NULL COMMENT 'create/relogin',
  `target_account_id` BIGINT UNSIGNED NOT NULL DEFAULT 0,
  `expected_credential_version` BIGINT UNSIGNED NOT NULL DEFAULT 0,
  `result_account_id` BIGINT UNSIGNED NOT NULL DEFAULT 0,
  `status` VARCHAR(32) NOT NULL DEFAULT 'waiting_credentials',
  `manifest` JSON NOT NULL,
  `platform_subject_hash` CHAR(64) NOT NULL DEFAULT '',
  `candidate_cipher` MEDIUMTEXT NULL COMMENT 'master-key AES-GCM Bundle v2 with session AAD',
  `candidate_digest` CHAR(64) NOT NULL DEFAULT '',
  `validation_worker_id` VARCHAR(64) NOT NULL DEFAULT '',
  `validation_attempts` INT NOT NULL DEFAULT 0,
  `validation_egress` VARCHAR(20) NOT NULL DEFAULT '' COMMENT 'direct/proxy only; never stores proxy URL',
  `validation_proxy_id` BIGINT UNSIGNED NOT NULL DEFAULT 0,
  `error_code` VARCHAR(64) NOT NULL DEFAULT '',
  `error_message` VARCHAR(500) NOT NULL DEFAULT '',
  `expires_at` TIMESTAMP NOT NULL,
  `uploaded_at` TIMESTAMP NULL DEFAULT NULL,
  `validated_at` TIMESTAMP NULL DEFAULT NULL,
  `created_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  `updated_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
  `active_target_account_id` BIGINT UNSIGNED
    GENERATED ALWAYS AS (
      CASE
        WHEN `mode` = 'relogin'
          AND `target_account_id` > 0
          AND `status` IN ('waiting_credentials', 'uploaded', 'validating')
        THEN `target_account_id`
        ELSE NULL
      END
    ) STORED,
  PRIMARY KEY (`id`),
  UNIQUE KEY `uk_desktop_device_request` (`device_id`, `client_request_id`),
  UNIQUE KEY `uk_desktop_active_target` (`active_target_account_id`),
  KEY `idx_desktop_session_owner` (`tenant_id`, `user_id`, `device_id`, `created_at`),
  KEY `idx_desktop_session_status` (`status`, `expires_at`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci
  COMMENT='desktop local-login credential handoff sessions';
