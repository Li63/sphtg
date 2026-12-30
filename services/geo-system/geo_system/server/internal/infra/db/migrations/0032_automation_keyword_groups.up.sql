-- 0032_automation_keyword_groups.up.sql
--
-- 自动任务模板:关键词矩阵从"单选"扩展为"多选 + 分发策略",同时去掉发布模式选择。
--
-- 背景:
--   - 旧字段 `keyword_group_id` 是单个矩阵 ID,模板每次跑都用同一组关键词,
--     长期会让产文重复度变高、风控风险上升。
--   - 现在允许配置多组矩阵,按 `keyword_group_strategy` 在每次跑时挑一组,
--     与 prompt_strategy 同理(random / round_robin / first)。
--   - publish_mode 从 UI 上移除,后端字段保留但默认 'auto'(老数据自动迁移)。
--
-- 兼容性:
--   - 保留 `keyword_group_id` 字段以兼容老数据与 executor 单矩阵分支;
--     当 `keyword_group_ids` 非空时 executor 优先取数组中按策略选出的一个,
--     回填到 keyword_group_id 语义(逻辑层处理,不再要求 SQL 层一致)。

ALTER TABLE `automation_templates`
  ADD COLUMN `keyword_group_ids` JSON NULL
      COMMENT '关键词矩阵 ID 多选(JSON 数组);为空时使用 keyword_group_id 兼容旧记录'
      AFTER `keyword_group_id`,
  ADD COLUMN `keyword_group_strategy` VARCHAR(20) NOT NULL DEFAULT 'random'
      COMMENT '关键词矩阵多选时的挑选策略:random / round_robin / first'
      AFTER `keyword_group_ids`;

-- 把老记录的单 ID 同步到新数组字段,确保 executor 切换到新分支后老模板不丢配置。
UPDATE `automation_templates`
   SET `keyword_group_ids` = JSON_ARRAY(`keyword_group_id`)
 WHERE `keyword_group_id` > 0
   AND `keyword_group_ids` IS NULL;

-- 老数据如果残留 'manual' 模式,统一拨成 'auto' — UI 已不再暴露该选项。
UPDATE `automation_templates`
   SET `publish_mode` = 'auto'
 WHERE `publish_mode` = 'manual';
