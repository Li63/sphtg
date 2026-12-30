-- 回滚 0005(谨慎使用)

ALTER TABLE `automation_templates`
  DROP COLUMN `platform_strategy`,
  DROP COLUMN `prompt_strategy`;

ALTER TABLE `prompt_templates`
  DROP COLUMN `word_count_range`,
  DROP COLUMN `industry`,
  DROP COLUMN `article_type`;

ALTER TABLE `keyword_groups`
  DROP COLUMN `dimensions`;

-- CONVERT TO CHARACTER SET 不回滚,避免数据丢失。
