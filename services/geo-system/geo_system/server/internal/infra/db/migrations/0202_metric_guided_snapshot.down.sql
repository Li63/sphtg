DROP TABLE IF EXISTS `metric_guided_snapshots`;

ALTER TABLE `metric_queries`
  DROP INDEX `idx_metric_queries_tenant_result`,
  DROP COLUMN `guidance_brand_name`,
  DROP COLUMN `result_mode`;

ALTER TABLE `metric_tasks`
  DROP INDEX `idx_metric_tasks_tenant_archived_created`,
  DROP COLUMN `archived_at`;
