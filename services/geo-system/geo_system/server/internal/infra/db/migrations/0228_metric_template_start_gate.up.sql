-- Serialize automatic metric task preparation across scheduler instances.
-- Cron slots remain in metric_template_runs; this gate controls actual starts.
CREATE TABLE metric_template_start_gate (
  id TINYINT UNSIGNED NOT NULL PRIMARY KEY,
  next_allowed_at DATETIME(3) NOT NULL DEFAULT '1970-01-01 00:00:00.000',
  updated_at DATETIME(3) NOT NULL,
  CONSTRAINT chk_metric_template_start_gate_id CHECK (id = 1)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

INSERT INTO metric_template_start_gate (id, next_allowed_at, updated_at)
VALUES (1, '1970-01-01 00:00:00.000', NOW(3));
