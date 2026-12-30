ALTER TABLE metric_queries
  DROP KEY idx_metric_query_task_account_status,
  DROP KEY idx_metric_query_proxy_status_completed,
  DROP KEY idx_metric_query_account_status_completed,
  DROP KEY idx_metric_query_dispatch_lease,
  DROP COLUMN heartbeat_at,
  DROP COLUMN dispatch_instance_id,
  DROP COLUMN dispatch_engine,
  DROP COLUMN dispatch_owner;
DROP TABLE IF EXISTS metric_query_dispatch_gate;
DROP TABLE IF EXISTS metric_query_waiters;
