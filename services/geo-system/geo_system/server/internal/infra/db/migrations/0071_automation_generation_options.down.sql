-- 回滚 0071。
ALTER TABLE `automation_templates`
  DROP COLUMN `word_count_range`,
  DROP COLUMN `include_contact_info`,
  DROP COLUMN `knowledge_item_ids`;
