-- ============================================================================
-- 0005 · 关键词矩阵 5 维 + 提示词结构化字段 + 自动任务策略 + 字符集兜底
--
-- 1) 历史数据库可能因 server-level 字符集默认不是 utf8mb4,导致中文写入报
--    Error 1366。这里对几个会写中文的表显式 CONVERT TO CHARACTER SET 兜底。
-- 2) keyword_groups 加 dimensions JSON 字段,装 5 维(core/industry/region/prefix/suffix)
-- 3) prompt_templates 加 article_type / industry / word_count_range
-- 4) automation_templates 加 prompt_strategy / platform_strategy
-- ============================================================================

-- ── 字符集兜底 ───────────────────────────────────────────────────────────────
-- 只 CONVERT 业务表;系统表(setup_state / system_settings 等)略,因为它们字段都是 ascii。
ALTER TABLE `organizations`        CONVERT TO CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci;
ALTER TABLE `users`                CONVERT TO CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci;
ALTER TABLE `api_providers`        CONVERT TO CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci;
ALTER TABLE `prompt_templates`     CONVERT TO CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci;
ALTER TABLE `knowledge_items`      CONVERT TO CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci;
ALTER TABLE `knowledge_chunks`     CONVERT TO CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci;
ALTER TABLE `keyword_groups`       CONVERT TO CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci;
ALTER TABLE `keyword_dictionary`   CONVERT TO CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci;
ALTER TABLE `keyword_targets`      CONVERT TO CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci;
ALTER TABLE `conversion_goals`     CONVERT TO CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci;
ALTER TABLE `media_items`          CONVERT TO CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci;
ALTER TABLE `articles`             CONVERT TO CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci;
ALTER TABLE `batch_tasks`          CONVERT TO CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci;
ALTER TABLE `platform_accounts`    CONVERT TO CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci;
ALTER TABLE `publish_records`      CONVERT TO CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci;
ALTER TABLE `automation_templates` CONVERT TO CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci;
ALTER TABLE `platform_publish_rules` CONVERT TO CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci;
ALTER TABLE `proxy_pool`           CONVERT TO CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci;

-- ── 关键词矩阵 5 维 ──────────────────────────────────────────────────────────
-- dimensions 结构:{ "core":[], "industry":[], "region":[], "prefix":[], "suffix":[] }
-- 旧 primary_keywords / sub_keywords 字段保留(兼容已存在数据 + 兼容 Expand 回退)
ALTER TABLE `keyword_groups`
  ADD COLUMN `dimensions` JSON NULL COMMENT '5 维:core/industry/region/prefix/suffix' AFTER `sub_keywords`;

-- ── 提示词模板结构化字段 ─────────────────────────────────────────────────────
-- article_type:排行榜/对比测评/问答/指南/场景体验/通用 等业务标签
-- industry:面向哪个行业
-- word_count_range:期望字数,例 "1500-2500"
ALTER TABLE `prompt_templates`
  ADD COLUMN `article_type`     VARCHAR(40)  NOT NULL DEFAULT '' AFTER `category`,
  ADD COLUMN `industry`         VARCHAR(60)  NOT NULL DEFAULT '' AFTER `article_type`,
  ADD COLUMN `word_count_range` VARCHAR(40)  NOT NULL DEFAULT '' AFTER `industry`;

-- ── 自动任务模板:多选时的策略 ────────────────────────────────────────────────
-- prompt_strategy / platform_strategy:每次跑时如何从多选里挑一个
--   round_robin:按 last_run 时钟轮询(基于 last_run_at 取模)
--   random:每次随机
--   first:总是第一个(默认,兼容旧行为)
ALTER TABLE `automation_templates`
  ADD COLUMN `prompt_strategy`   VARCHAR(20) NOT NULL DEFAULT 'random' AFTER `prompt_template_ids`,
  ADD COLUMN `platform_strategy` VARCHAR(20) NOT NULL DEFAULT 'round_robin' AFTER `target_platforms`;
