-- One audited, human-approved release of a stranded manual browser session.
-- Deliberately excludes cookies, browser captures and account login identifiers.
CREATE TABLE metric_manual_session_release_audits (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  manifest_hash CHAR(64) NOT NULL,
  session_id BIGINT UNSIGNED NOT NULL,
  tenant_id BIGINT UNSIGNED NOT NULL,
  target_account_id BIGINT UNSIGNED NOT NULL,
  worker_id VARCHAR(64) NOT NULL,
  original_status VARCHAR(20) NOT NULL,
  original_phase VARCHAR(32) NOT NULL,
  manual_confirm TINYINT(1) NOT NULL,
  abort_unconfirmed_validation TINYINT(1) NOT NULL DEFAULT 0,
  final_status VARCHAR(20) NOT NULL,
  backup_sha256 CHAR(64) NOT NULL,
  operator_name VARCHAR(100) NOT NULL,
  exit_evidence VARCHAR(500) NOT NULL,
  confirmed_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  PRIMARY KEY (id),
  UNIQUE KEY uk_metric_manual_release_manifest (manifest_hash),
  UNIQUE KEY uk_metric_manual_release_session (session_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci
  COMMENT='Audited stranded metric manual browser release';
