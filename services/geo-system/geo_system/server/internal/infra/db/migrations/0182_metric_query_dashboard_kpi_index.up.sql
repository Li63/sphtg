CREATE INDEX `idx_mq_tenant_eval_status_completed`
  ON `metric_queries` (`tenant_id`, `eval_kind`, `status`, `completed_at`, `id`);
