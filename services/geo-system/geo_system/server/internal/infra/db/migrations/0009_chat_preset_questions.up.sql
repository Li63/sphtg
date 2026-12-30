-- ============================================================================
-- 0009 · chat_settings 加 preset_questions(预设问题) + show_preset_questions(显隐开关)
--
-- 配套问题 6:AI 客服首次问好后,允许企业配置一组预设问题(常见问题快捷按钮),
-- 访客点击直接发问;支持企业手填或 AI 基于知识库自动生成。
-- ============================================================================

ALTER TABLE `chat_settings`
  ADD COLUMN `show_preset_questions` TINYINT(1) NOT NULL DEFAULT 1
    COMMENT '是否在 widget 首次打开时展示预设问题快捷按钮' AFTER `welcome_message`,
  ADD COLUMN `preset_questions` JSON NULL
    COMMENT '预设问题数组,如 ["你们价格?","如何试用?"]' AFTER `show_preset_questions`;
