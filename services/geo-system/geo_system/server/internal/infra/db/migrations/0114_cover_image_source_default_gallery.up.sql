-- ============================================================================
-- 0114 · automation_templates.cover_image_source 默认值 'ai' → 'gallery'。
--
-- 产品决策:文章「生成完成后自动配封面图」默认走「图库选图」(从图库分类随机取已有图片),
-- 而非每次 AI 生图——避免每次生成都要手动切来源、并省生图额度。仅改封面来源默认值;正文插图
-- inline_image_source 默认仍为 'ai'(且正文自动插图本身默认关闭)。
--
-- 只改 DEFAULT,不回填存量模板:存量行已显式存 'ai'/'gallery',尊重用户历史选择;新建模板用新默认。
-- ============================================================================
ALTER TABLE `automation_templates`
  MODIFY COLUMN `cover_image_source` VARCHAR(20) NOT NULL DEFAULT 'gallery'
    COMMENT '封面配图来源:gallery=图库分类随机选(默认);ai=AI 生图';
