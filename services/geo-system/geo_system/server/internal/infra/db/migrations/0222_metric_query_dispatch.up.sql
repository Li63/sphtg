-- Durable account FIFO and one database admission gate shared by all schedulers.
CREATE TABLE metric_query_waiters (
  query_id BIGINT UNSIGNED NOT NULL,
  task_id BIGINT UNSIGNED NOT NULL,
  tenant_id BIGINT UNSIGNED NOT NULL,
  account_id BIGINT UNSIGNED NOT NULL,
  proxy_id BIGINT UNSIGNED NOT NULL DEFAULT 0,
  wait_reason VARCHAR(24) NOT NULL DEFAULT 'account_busy',
  waiting_since TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  next_eligible_at TIMESTAMP NULL DEFAULT NULL,
  PRIMARY KEY (query_id),
  KEY idx_metric_waiter_account_fifo (account_id, waiting_since, query_id),
  KEY idx_metric_waiter_task (task_id),
  KEY idx_metric_waiter_due (next_eligible_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE metric_query_dispatch_gate (
  id TINYINT UNSIGNED NOT NULL PRIMARY KEY,
  updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;
INSERT INTO metric_query_dispatch_gate (id) VALUES (1);

ALTER TABLE metric_queries
  ADD COLUMN dispatch_owner VARCHAR(64) NOT NULL DEFAULT '' AFTER dispatch_state,
  ADD COLUMN dispatch_engine VARCHAR(16) NOT NULL DEFAULT '' AFTER dispatch_owner,
  ADD COLUMN dispatch_instance_id VARCHAR(64) NOT NULL DEFAULT '' AFTER dispatch_engine,
  ADD COLUMN heartbeat_at TIMESTAMP NULL DEFAULT NULL AFTER dispatch_instance_id,
  ADD KEY idx_metric_query_account_status_completed (account_id, status, completed_at),
  ADD KEY idx_metric_query_proxy_status_completed (proxy_id, status, completed_at),
  ADD KEY idx_metric_query_dispatch_lease (dispatch_owner, status, heartbeat_at),
  ADD KEY idx_metric_query_task_account_status (task_id, account_id, status, id);
