-- 回滚 0108:去掉控制台导航自定义列(回到"一律内置默认文案")。
ALTER TABLE `agent_brandings` DROP COLUMN `portal_nav_config`;
