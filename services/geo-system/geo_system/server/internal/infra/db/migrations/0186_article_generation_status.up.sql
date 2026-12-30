-- 0186 · 文章生成结果状态
--
-- articles.status 表示文章发布状态；此前批量生成的质量检查失败与计费暂缓都借用 draft，
-- 前端无法区分“可人工确认”的质量误判与“严禁绕过扣费”的计费拦截。
ALTER TABLE `articles`
  ADD COLUMN `generation_status` VARCHAR(24) NOT NULL DEFAULT ''
    COMMENT '生成结果:succeeded/needs_review/billing_hold;空=不适用'
    AFTER `generation_attempted_segments`,
  ADD KEY `idx_articles_generation_status` (`tenant_id`, `batch_task_id`, `generation_status`, `status`);

-- 历史 AI 成功稿统一回填 succeeded。非 AI/手写文章保持空值。
UPDATE `articles`
SET `generation_status` = 'succeeded'
WHERE `model_snapshot` <> '';

-- 批量/后台生成保留下来的草稿按受控失败原因拆分。计费原因必须优先匹配，
-- 其余草稿均视为需要人工检查的质量结果。
UPDATE `articles`
SET `generation_status` = CASE
  WHEN `review_note` LIKE '最终字数对应的算力余额不足%'
    OR `review_note` LIKE '生成扣费失败%'
    OR `review_note` LIKE '%计费暂缓草稿%'
    THEN 'billing_hold'
  ELSE 'needs_review'
END
WHERE `model_snapshot` <> ''
  AND `batch_task_id` > 0
  AND `status` = 'draft';
