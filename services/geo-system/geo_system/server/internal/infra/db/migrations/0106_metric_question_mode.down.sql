-- 回滚 0106:去掉出题模式列(回到「拓词一律走 LLM 改写」)。
ALTER TABLE `metric_tasks` DROP COLUMN `question_mode`;
ALTER TABLE `metric_automation_templates` DROP COLUMN `question_mode`;
