-- 回滚 0118。
ALTER TABLE `metric_queries` DROP COLUMN `citations`;
ALTER TABLE `metric_rules` DROP COLUMN `citation_selectors`;
