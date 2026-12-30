-- ============================================================================
-- 0117 · 多模态模型标志 + 图库图片标注。
--
-- 1) api_providers.multimodal:LLM 模型配置增加「是否多模态(可看图)」标志。多模态模型用于对
--    媒体图库图片做自动标注(看图 → 生成描述 + 标签),进而支持「按标注智能选图」。
-- 2) media_items.description / annotation_status:图片标注(自然语言描述),可自动生成 + 人工二次
--    修改 + 重新标注。annotation_status:none=未标注 / pending=标注中 / done=已标注 / failed=失败。
--    既有 tags(JSON)列复用为结构化标签;智能选图按 description + tags 文本匹配文章主题。
-- ============================================================================
ALTER TABLE `api_providers`
  ADD COLUMN `multimodal` TINYINT(1) NOT NULL DEFAULT 0
    COMMENT '是否多模态模型(可看图输入):1=支持,用于图片标注/智能选图;0=纯文本' AFTER `enabled`;

ALTER TABLE `media_items`
  ADD COLUMN `description` TEXT NOT NULL
    COMMENT '图片标注/描述(多模态模型自动生成,可人工二次修改/重标注),用于按标注智能选图' AFTER `prompt`,
  ADD COLUMN `annotation_status` VARCHAR(20) NOT NULL DEFAULT 'none'
    COMMENT '标注状态:none=未标注/pending=标注中/done=已标注/failed=失败' AFTER `description`;
