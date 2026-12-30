-- 回滚 0090:去掉各业务表的 seq_no 列与索引,再删计数器表。
ALTER TABLE `articles`              DROP KEY `idx_tenant_seq`, DROP COLUMN `seq_no`;
ALTER TABLE `batch_tasks`           DROP KEY `idx_tenant_seq`, DROP COLUMN `seq_no`;
ALTER TABLE `keyword_groups`        DROP KEY `idx_tenant_seq`, DROP COLUMN `seq_no`;
ALTER TABLE `keyword_targets`       DROP KEY `idx_tenant_seq`, DROP COLUMN `seq_no`;
ALTER TABLE `knowledge_items`       DROP KEY `idx_tenant_seq`, DROP COLUMN `seq_no`;
ALTER TABLE `prompt_templates`      DROP KEY `idx_tenant_seq`, DROP COLUMN `seq_no`;
ALTER TABLE `automation_templates`  DROP KEY `idx_tenant_seq`, DROP COLUMN `seq_no`;
ALTER TABLE `conversion_goals`      DROP KEY `idx_tenant_seq`, DROP COLUMN `seq_no`;
ALTER TABLE `metric_tasks`          DROP KEY `idx_tenant_seq`, DROP COLUMN `seq_no`;
ALTER TABLE `leads`                 DROP KEY `idx_tenant_seq`, DROP COLUMN `seq_no`;

DROP TABLE IF EXISTS `tenant_seq_counters`;
