ALTER TABLE platform_accounts
  ADD COLUMN manual_credential_updated_at DATETIME(6) NULL,
  ADD COLUMN metric_refresh_revision BIGINT UNSIGNED NOT NULL DEFAULT 0;

CREATE TABLE metric_query_insight_jobs (
  query_id BIGINT UNSIGNED NOT NULL PRIMARY KEY,
  task_id BIGINT UNSIGNED NOT NULL,
  state VARCHAR(16) NOT NULL DEFAULT 'pending',
  owner VARCHAR(128) NOT NULL DEFAULT '',
  lease_until DATETIME(6) NULL,
  created_at DATETIME(6) NOT NULL,
  updated_at DATETIME(6) NOT NULL,
  KEY idx_insight_jobs_ready (state, lease_until),
  KEY idx_insight_jobs_task (task_id, state)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;
