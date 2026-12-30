-- 回滚 0070。
ALTER TABLE `prompt_templates`
  DROP COLUMN `content_locked`,
  DROP COLUMN `source_system_id`;
