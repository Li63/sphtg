-- 回滚 0116:移除 metric_queries.retry_count。
ALTER TABLE `metric_queries`
  DROP COLUMN `retry_count`;
