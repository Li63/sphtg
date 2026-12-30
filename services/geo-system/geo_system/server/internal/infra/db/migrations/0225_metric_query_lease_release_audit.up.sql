-- Content-free, immutable record of an explicitly approved browser lease release.
CREATE TABLE metric_query_lease_release_audits (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  manifest_hash CHAR(64) NOT NULL,
  query_id BIGINT UNSIGNED NOT NULL,
  task_id BIGINT UNSIGNED NOT NULL,
  tenant_id BIGINT UNSIGNED NOT NULL,
  account_id BIGINT UNSIGNED NOT NULL,
  dispatch_owner VARCHAR(64) NOT NULL,
  dispatch_instance_id VARCHAR(64) NOT NULL DEFAULT '',
  dispatch_engine VARCHAR(16) NOT NULL DEFAULT '',
  original_status VARCHAR(20) NOT NULL,
  final_status VARCHAR(20) NOT NULL,
  backup_sha256 CHAR(64) NOT NULL,
  operator_name VARCHAR(100) NOT NULL,
  exit_evidence VARCHAR(500) NOT NULL,
  confirmed_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  PRIMARY KEY (id),
  UNIQUE KEY uk_metric_query_lease_release_manifest (manifest_hash),
  KEY idx_metric_query_lease_release_query (query_id, confirmed_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci
  COMMENT='Manual metric query lease release; no question or answer content';
