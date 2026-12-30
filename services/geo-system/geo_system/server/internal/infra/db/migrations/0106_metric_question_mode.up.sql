-- ============================================================================
-- 0106 · AI 测评「出题模式」开关 question_mode
--
-- 背景:拓词(关键词矩阵展开词)→ 提问 默认走 LLM 二次改写(每个拓词改写成一条自然提问)。
--   部分客户希望【直接用拓词原文当提问】去问各 AI 平台,不要 AI 二次改写(改写偶有跑题、与拓词不沾边)。
--   本迁移加 question_mode 列:
--     ai     默认。每个工作词交 LLM 改写成自然提问(现有行为,零回归)。
--     direct 直接把每个工作词原文当作一条提问,跳过 LLM(品牌词仍过滤,覆盖台账照常推进)。
--
--   手动测评任务(metric_tasks)与自动测评模板(metric_automation_templates)各加一列;
--   自动派发时模板的 question_mode 透传进 task。既有行默认 'ai',行为零回归,无需数据回填。
-- ============================================================================

ALTER TABLE `metric_tasks`
  ADD COLUMN `question_mode` VARCHAR(16) NOT NULL DEFAULT 'ai'
    COMMENT '出题模式:ai(LLM 改写拓词成自然提问)/direct(直接用拓词原文当提问,跳过 LLM)' AFTER `keyword_pick_count`;

ALTER TABLE `metric_automation_templates`
  ADD COLUMN `question_mode` VARCHAR(16) NOT NULL DEFAULT 'ai'
    COMMENT '出题模式:ai(LLM 改写拓词成自然提问)/direct(直接用拓词原文当提问,跳过 LLM)' AFTER `keyword_pick_count`;
