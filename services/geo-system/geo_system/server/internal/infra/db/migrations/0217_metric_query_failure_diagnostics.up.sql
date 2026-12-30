ALTER TABLE metric_queries
  ADD COLUMN failure_stage VARCHAR(32) NOT NULL DEFAULT '' AFTER error,
  ADD COLUMN failure_reason VARCHAR(32) NOT NULL DEFAULT '' AFTER failure_stage,
  ADD COLUMN dispatch_state VARCHAR(16) NOT NULL DEFAULT '' AFTER failure_reason;
