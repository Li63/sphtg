-- 0113 down · 回滚 eval_kind 三列 + 索引
DROP INDEX `idx_mq_tenant_evalkind_status` ON `metric_queries`;
ALTER TABLE `metric_queries` DROP COLUMN `eval_kind`;
ALTER TABLE `metric_automation_templates` DROP COLUMN `eval_kind`;
ALTER TABLE `metric_tasks` DROP COLUMN `eval_kind`;
