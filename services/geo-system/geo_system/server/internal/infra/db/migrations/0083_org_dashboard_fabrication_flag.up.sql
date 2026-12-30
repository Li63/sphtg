-- 企业「AI 数据看板·真假参半」逐代理授权开关。
-- 看板本身(开通+公开分享)代理照常可用;此开关仅控制代理能否把 dashboard_fake_ratio 调到 >0(掺水/美化)。
-- 默认 0(禁):代理只能出纯真实面板(ratio 一律按 0 装配)。由中心超管逐代理开启。
--   dashboard_fabrication_allowed  0=禁(默认) 1=许;仅对 org_type='agent' 行有意义
-- 设计:超管直客(parent_agent_id=0)不受此开关约束;node 独立部署经中心联邦 /node/account 下发该位,连不上中心时 fail-closed 纯真。
ALTER TABLE `organizations`
  ADD COLUMN `dashboard_fabrication_allowed` TINYINT NOT NULL DEFAULT 0
    COMMENT '看板真假参半授权;0=禁(默认) 1=许;仅 org_type=agent 有意义;由中心超管控制' AFTER `dashboard_share_token`;
