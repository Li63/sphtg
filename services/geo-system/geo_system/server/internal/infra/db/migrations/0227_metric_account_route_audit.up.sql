CREATE TABLE metric_account_route_audits (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
  manifest_hash CHAR(64) NOT NULL,
  account_id BIGINT UNSIGNED NOT NULL,
  tenant_id BIGINT UNSIGNED NOT NULL,
  platform_code VARCHAR(40) NOT NULL,
  source_proxy_id BIGINT UNSIGNED NOT NULL,
  target_proxy_id BIGINT UNSIGNED NOT NULL,
  credential_version BIGINT UNSIGNED NOT NULL,
  pending_queries INT UNSIGNED NOT NULL,
  backup_sha256 CHAR(64) NOT NULL,
  operator_name VARCHAR(100) NOT NULL,
  validated_at TIMESTAMP NOT NULL,
  created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  UNIQUE KEY uk_metric_account_route_manifest (manifest_hash),
  KEY idx_metric_account_route_account (account_id, created_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;
