-- ============================================================================
-- 0086 · 自动任务模板「配图来源」(AI 生成 / 图库分类随机选)
--
-- 与单篇/批量生成对齐(需求3):封面与正文插图各自独立选来源。自动任务定时跑无法交互配置,
-- 故把来源持久化到模板上(同 0071 把生成选项落模板的做法)。
--   *_image_source        = 'ai'(默认,AI 生图) / 'gallery'(从指定图库分类随机选已有图片)
--   *_gallery_category_id  图库分类 id(0=默认分类),仅 source=gallery 时生效
-- ============================================================================

ALTER TABLE `automation_templates`
  ADD COLUMN `cover_image_source` VARCHAR(20) NOT NULL DEFAULT 'ai'
    COMMENT '封面来源:ai=AI生图;gallery=图库分类随机选' AFTER `auto_inline_images`,
  ADD COLUMN `cover_gallery_category_id` BIGINT UNSIGNED NOT NULL DEFAULT 0
    COMMENT '封面图库分类id(0=默认分类),仅 cover_image_source=gallery 生效' AFTER `cover_image_source`,
  ADD COLUMN `inline_image_source` VARCHAR(20) NOT NULL DEFAULT 'ai'
    COMMENT '正文插图来源:ai=AI生图;gallery=图库分类随机选' AFTER `cover_gallery_category_id`,
  ADD COLUMN `inline_gallery_category_id` BIGINT UNSIGNED NOT NULL DEFAULT 0
    COMMENT '正文插图图库分类id(0=默认分类),仅 inline_image_source=gallery 生效' AFTER `inline_image_source`;
