-- 0032_automation_keyword_groups.down.sql
--
-- 回滚:删掉新增的多矩阵字段。`publish_mode` 修复不可逆(没必要回写 manual)。

ALTER TABLE `automation_templates`
  DROP COLUMN `keyword_group_ids`,
  DROP COLUMN `keyword_group_strategy`;
