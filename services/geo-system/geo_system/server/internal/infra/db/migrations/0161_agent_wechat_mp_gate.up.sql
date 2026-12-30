-- ============================================================================
-- 0161 · 「商学院 · 微信公众号(推送渠道)」代理能力位(超管逐代理授权,同 0158 GEO 体检模式)。
--
-- 背景:公众号板块此前对所有代理恒开 —— 代理端商学院固定出现「推送渠道(微信公众号)」配置标签,
-- 配置并启用后其名下客户门户显示「运营学堂」(关注公众号收通知 + 运营内容)。平台无法按代理收放
-- 这块能力。
--
-- 需求是【超管在代理管理列表逐代理授权,关闭后完全不显示】:
--   wechat_mp_agent_enabled=1 → 现状语义:代理端显示「推送渠道」配置;客户学堂可见性仍=
--                               学堂总闸(0153) ∧ 已配置 enabled 公众号;
--   wechat_mp_agent_enabled=0 → 公众号板块完全不显示,表现同"未配置公众号":代理端商学院隐藏
--                               「推送渠道」标签且配置接口 403;公众号解析(ResolveForTenant)一律
--                               落空 → 名下客户的「运营学堂」整体隐藏、扫码绑定/微信业务推送停发。
--
-- 默认 0(不开放,与 geo_checkup_enabled 同姿态);下方回填对【已配置过代理公众号】的存量代理置 1,
-- 保证升级瞬间不打断任何在用的公众号推送/学堂。新代理需超管显式授权。
-- 节点形态(节点代理=自己部署的超管)走对等的节点级设置:系统设置 node_wechat_mp_off。
-- 仅 org_type='agent' 行有意义。
-- ============================================================================
ALTER TABLE organizations
  ADD COLUMN wechat_mp_agent_enabled TINYINT(1) NOT NULL DEFAULT 0
    COMMENT '商学院·公众号推送渠道代理能力位;默认0=未授权(超管在代理管理逐代理开);0时代理端配置标签+客户端学堂/绑定/推送全部不可用(同未配置公众号);仅 org_type=agent 有意义'
    AFTER geo_checkup_enabled;

-- 存量回填:已配置过自有公众号的代理视为在用,自动授权,升级不打断其推送与客户学堂。
UPDATE organizations o
  JOIN wechat_official_accounts w
    ON w.owner_type = 'agent' AND w.agent_tenant_id = o.id
  SET o.wechat_mp_agent_enabled = 1
  WHERE o.org_type = 'agent';
