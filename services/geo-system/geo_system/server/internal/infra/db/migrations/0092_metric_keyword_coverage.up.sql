-- ============================================================================
-- 0092 · AI 测评「词级覆盖台账」+ 提问源词
--
-- 背景(用户诉求 4/5/6):
--   旧模型是「1 个关键词矩阵 = 1 条提问」,矩阵里的展开词只作 AI 出题样例,
--   无法回答「最终一共给客户做了多少词」这个交付口径。本迁移把【词】变成工作单元:
--     · 多选关键词矩阵 → 笛卡尔展开 + 去重 = 词池;
--     · 每次测评按「随机 / 轮询(rotate)」从词池取 N 个工作词出 N 题;
--     · 每条提问记录它取用了哪些源词(source_words);
--     · 累计覆盖词数 = COUNT(DISTINCT word) 来自下方台账,供交付统计 + AI 看板真实 KPI。
--
-- rotate(轮询)靠台账实现「跨任务推进、最终覆盖全池」:每次优先取
--   never-used / 最久未用 的词,做完即写回 last_used_at,下次自然取下一批。
-- ============================================================================

-- ─── 1. 词级覆盖台账(每租户每个做过的词一行) ───────────────────────────────
--   word_hash = md5(lower(trim(word))):唯一去重键(word 本身可超 191 字节索引上限,
--   且不同大小写/空白应视为同一词)。word 原文保留,供台账/看板原样展示。
CREATE TABLE `metric_keyword_coverage` (
  `id`            BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `tenant_id`     BIGINT UNSIGNED NOT NULL,
  `word`          VARCHAR(255) NOT NULL COMMENT '展开后的关键词(笛卡尔组合,如「保定玻璃钢格栅多少钱」)',
  `word_hash`     CHAR(32) NOT NULL COMMENT 'md5(lower(trim(word))),唯一去重键',
  `times`         INT UNSIGNED NOT NULL DEFAULT 0 COMMENT '该词累计被生成进提问的次数',
  `first_used_at` TIMESTAMP NULL DEFAULT NULL,
  `last_used_at`  TIMESTAMP NULL DEFAULT NULL,
  `created_at`    TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  `updated_at`    TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
  PRIMARY KEY (`id`),
  UNIQUE KEY `uk_tenant_word` (`tenant_id`, `word_hash`),
  KEY `idx_tenant_lastused` (`tenant_id`, `last_used_at`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci COMMENT='每租户 AI 测评关键词覆盖台账(轮询去重 + 累计交付词数)';

-- ─── 2. 提问记录源词(用于覆盖统计) ──────────────────────────────────────────
--   JSON 数组,如 ["保定玻璃钢格栅多少钱"];旧数据为 NULL,统计时跳过。
ALTER TABLE `metric_questions`
  ADD COLUMN `source_words` JSON NULL COMMENT '该提问取用的关键词矩阵展开词(用于覆盖统计)' AFTER `intent`;
