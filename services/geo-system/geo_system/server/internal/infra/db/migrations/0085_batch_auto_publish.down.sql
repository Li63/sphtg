-- 回滚 0085。
DROP TABLE IF EXISTS `batch_publish_jobs`;

ALTER TABLE `batch_tasks`
  DROP COLUMN `publish_config`,
  DROP COLUMN `auto_publish`;
