-- ============================================================================
-- 0113 · AI 测评「双轨」测评类型 eval_kind(可见度 / 口碑品牌词)
--
-- 背景:AI 测评默认是【可见度测评】—— 模拟不知道品牌的真实用户,问泛需求/品类问题
--   (问题里禁止出现品牌名),测 AI 会不会主动推荐本品牌。这是核心 KPI,方法论上必须禁品牌名。
--   但有些客户的拓词本就带品牌名,且存在第二类合法诉求【口碑/品牌词测评】——直接问本品牌
--   (「XX 怎么样 / 靠谱吗 / 口碑如何 / 和竞品比」),测 AI 评价本品牌时的口碑(正负/推荐力度)。
--   这类问题【必须带品牌名】,方向与可见度正相反。
--
--   本迁移加 eval_kind 列实现双轨:
--     unbranded 默认。可见度测评(禁品牌名,现有行为,零回归)。
--     branded   口碑/品牌词测评(问题须围绕品牌名;KPI 走情感/口碑,绝不计入可见度命中率)。
--
--   metric_tasks / metric_automation_templates 各加一列(自动派发时模板透传进 task)。
--   metric_queries 冗余一列(从 task 复制):供租户级聚合 SQL 不必 JOIN metric_tasks 即可按轨过滤,
--   确保 branded 的 query(几乎必然提及品牌)不污染租户级「可见度/曝光率」KPI。
--   既有行默认 'unbranded'(都是历史可见度数据),行为零回归,无需数据回填。
-- ============================================================================

ALTER TABLE `metric_tasks`
  ADD COLUMN `eval_kind` VARCHAR(16) NOT NULL DEFAULT 'unbranded'
    COMMENT '测评类型:unbranded(可见度,问题禁出品牌名)/branded(口碑品牌词,问题须围绕品牌名)' AFTER `question_mode`;

ALTER TABLE `metric_automation_templates`
  ADD COLUMN `eval_kind` VARCHAR(16) NOT NULL DEFAULT 'unbranded'
    COMMENT '同 metric_tasks.eval_kind;自动测评模板透传进 task' AFTER `question_mode`;

ALTER TABLE `metric_queries`
  ADD COLUMN `eval_kind` VARCHAR(16) NOT NULL DEFAULT 'unbranded'
    COMMENT '从所属 task 冗余:供租户级聚合按轨过滤(unbranded 计入可见度;branded 不计入,只走口碑)' AFTER `mentioned_brand`;

-- 租户级可见度聚合恒带 (tenant_id, eval_kind, status) 过滤,加联合索引避免全表扫。
CREATE INDEX `idx_mq_tenant_evalkind_status` ON `metric_queries` (`tenant_id`, `eval_kind`, `status`);
