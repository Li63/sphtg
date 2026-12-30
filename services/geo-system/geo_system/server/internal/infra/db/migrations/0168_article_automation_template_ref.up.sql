-- ============================================================================
-- 0168 · articles 新增 automation_template_id:自动任务产物结构化反查。
--
-- 背景:自动任务模板每次执行产出 1 篇文章,但 articles 与模板此前唯一的关联是
-- MarkApproved 写入 review_note 的自由文本「由自动任务 #<id> 生成」,无法按列反查,
-- 用户在「自动任务模板」页看不到任何产物,常误以为任务没有运行。
--
-- 本迁移:
--   1. 加列 automation_template_id(0=非自动任务产出),executor 生成文章后写入;
--   2. 加 (tenant_id, automation_template_id) 索引,支撑「查看产物」分页反查;
--   3. 存量回填:从 review_note 的固定格式「由自动任务 #<id> 生成」提取模板 id,
--      让老产物也能立即被查到(SUBSTRING_INDEX 兼容 MySQL 5.7,不依赖 REGEXP_SUBSTR)。
-- ============================================================================
ALTER TABLE `articles`
  ADD COLUMN `automation_template_id` BIGINT NOT NULL DEFAULT 0
    COMMENT '产出来源自动任务模板 id;0=非自动任务产出。供「自动任务模板→查看产物」反查' AFTER `keyword_group_id`,
  ADD INDEX `idx_articles_tenant_autotpl` (`tenant_id`, `automation_template_id`);

UPDATE `articles`
SET `automation_template_id` = CAST(SUBSTRING_INDEX(SUBSTRING_INDEX(`review_note`, '#', -1), ' ', 1) AS UNSIGNED)
WHERE `review_note` LIKE '由自动任务 #%生成'
  AND `automation_template_id` = 0;
