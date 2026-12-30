-- ============================================================================
-- 0123 · AI 客服「自动识别对话中的联系方式并入库」(R11)。
--
-- 背景:访客在对话里直接说出手机号/微信(如「13231194848 给我回电话」)时,旧实现只把它当
-- 一条聊天记录存着、永不进客资(leads)。本需求在服务端对【访客消息】做确定性抽取,命中即落客资。
--
-- 1) chat_settings.auto_capture_lead:企业级开关,默认开(贴合"自动抓客资"诉求,企业可在 AI 客服设置关闭)。
-- 2) leads (tenant_id, visitor_id) 索引:供"同访客已留资则复用、不重复建"去重查询(0006 leads 无此索引)。
-- ============================================================================
ALTER TABLE `chat_settings`
  ADD COLUMN `auto_capture_lead` TINYINT(1) NOT NULL DEFAULT 1
    COMMENT '是否自动识别对话中的联系方式并入库:1=开(默认) 0=关' AFTER `conversion_goal_id`;

ALTER TABLE `leads`
  ADD INDEX `idx_leads_tenant_visitor` (`tenant_id`, `visitor_id`);
