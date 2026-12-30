-- 回滚 0074。articles.keyword_group_id 的回滚已移至 0075.down(与 up 对称)。
ALTER TABLE `automation_templates`
  DROP COLUMN `media_rotate_cursor`,
  DROP COLUMN `analyze_target_customer`;

ALTER TABLE `metric_automation_templates`
  DROP COLUMN `keyword_rotate_cursor`,
  DROP COLUMN `keyword_pick_count`,
  DROP COLUMN `keyword_strategy`,
  DROP COLUMN `keyword_group_ids`;

ALTER TABLE `metric_tasks`
  DROP COLUMN `keyword_pick_count`,
  DROP COLUMN `keyword_strategy`,
  DROP COLUMN `keyword_group_ids`;

ALTER TABLE `keyword_groups`
  DROP COLUMN `target_customer`;
