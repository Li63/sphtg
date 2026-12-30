-- ============================================================================
-- 0103 · automation_templates 新增「自媒体通道」配置(自动发布到企业自有自媒体账号)。
--
-- 自动任务此前只能投放媒体广场;本列存自媒体通道 JSON:{enabled, account_ids[]}
-- (结构见 selfmedia.ChannelConfig)。executor 在文章 approved 后按配置派发
-- publish_records(免审核、免计费),实际浏览器发文由 selfmedia 对账循环执行,
-- 其配图门禁会等该文章的封面/插图生图完成后再发。NULL/空 = 不启用。
-- 批量生成的同款配置内嵌在 batch_tasks.publish_config JSON 里,无需新列。
-- ============================================================================
ALTER TABLE `automation_templates`
  ADD COLUMN `selfmedia` JSON NULL
    COMMENT '自媒体通道配置{enabled,account_ids};NULL=不启用';
