-- ============================================================================
-- 0133 · 公众号返工:从「平台/代理层」扩为支持「企业自有层」(R1)。
--
-- 旧模型(0124)只有 owner_type=platform|agent:企业访客扫码关注的是代理/平台的公众号,客资被挂在
-- 代理/平台名下——用户认为这是错的。正确形态:【每个企业客户配自己的微信公众号】收自己的客资;
-- 平台/代理的公众号保留,改用途为「商学院/品牌推送」。
--
-- 改动:
--   1) owner_type 取值新增 'tenant'(企业自有号);
--   2) 新增 tenant_id 列(owner_type='tenant' 时=该企业 id;platform/agent 行为 0);
--   3) 唯一键从 (owner_type, agent_tenant_id) 改为 (owner_type, agent_tenant_id, tenant_id),
--      使每个企业可有一行自有号,平台/代理行不受影响(tenant_id=0)。
--
-- 另:chat_settings 增「微信公众号关注是否自动落客资」开关(独立于 0123 的 auto_capture_lead:
-- 后者是"AI对话里识别联系方式",前者是"关注公众号即视作意向线索",语义不同故各一开关)。默认开。
-- ============================================================================
ALTER TABLE wechat_official_accounts
  ADD COLUMN tenant_id BIGINT NOT NULL DEFAULT 0
    COMMENT '企业自有号所属企业 id(owner_type=tenant 时有效;platform/agent 行为 0)'
    AFTER agent_tenant_id;

ALTER TABLE wechat_official_accounts
  DROP INDEX uniq_owner,
  ADD UNIQUE KEY uniq_owner_tenant (owner_type, agent_tenant_id, tenant_id);

ALTER TABLE chat_settings
  ADD COLUMN wechat_follow_auto_capture TINYINT(1) NOT NULL DEFAULT 1
    COMMENT '微信公众号关注是否自动落库为客资;1=自动(默认) 0=关闭;独立于 auto_capture_lead';
