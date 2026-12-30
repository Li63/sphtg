-- Each scheduled metric template slot is claimed once across scheduler instances.
CREATE TABLE metric_template_runs (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
  template_id BIGINT UNSIGNED NOT NULL,
  tenant_id BIGINT UNSIGNED NOT NULL,
  scheduled_slot VARCHAR(24) NOT NULL COMMENT 'Asia/Shanghai cron minute YYYYMMDDHHMM; C prefix means bounded catchup',
  scheduled_at DATETIME(3) NOT NULL COMMENT 'absolute UTC instant for deferred ordering',
  status VARCHAR(20) NOT NULL COMMENT 'deferred/claimed/working/enqueued/failed/skipped/superseded',
  task_id BIGINT UNSIGNED NULL,
  lease_owner VARCHAR(64) NOT NULL DEFAULT '',
  lease_until DATETIME(3) NULL,
  attempts INT UNSIGNED NOT NULL DEFAULT 0,
  error VARCHAR(500) NOT NULL DEFAULT '',
  created_at DATETIME(3) NOT NULL,
  updated_at DATETIME(3) NOT NULL,
  UNIQUE KEY uk_metric_template_run_slot (template_id, scheduled_slot),
  UNIQUE KEY uk_metric_template_run_task (task_id),
  KEY idx_metric_template_run_status (status, lease_until, id),
  KEY idx_metric_template_run_tenant (tenant_id, id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

ALTER TABLE metric_tasks
  ADD COLUMN template_run_id BIGINT UNSIGNED NULL COMMENT 'idempotent automatic template run; NULL for manual tasks',
  ADD UNIQUE KEY uk_metric_tasks_template_run (template_run_id);

-- Coverage increments for automatic runs commit with their question rows.
-- This unique event prevents a reclaimed run from counting a word twice.
CREATE TABLE metric_template_run_word_coverage (
  run_id BIGINT UNSIGNED NOT NULL,
  tenant_id BIGINT UNSIGNED NOT NULL,
  word_hash CHAR(32) NOT NULL,
  word VARCHAR(255) NOT NULL,
  created_at DATETIME(3) NOT NULL,
  PRIMARY KEY (run_id, word_hash),
  KEY idx_metric_template_run_word_tenant (tenant_id, word_hash)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;
