-- 0166 · 站群功能代理能力位
-- 超管在「代理管理」逐代理授权其能否配置/使用站群(含自建实例)。默认 0=未授权。
-- 关闭时:代理端站群菜单/配置/接口全隐藏+403(关闭即完全隐藏铁律)。仅 org_type=agent 有意义。
ALTER TABLE organizations
  ADD COLUMN station_group_agent_enabled TINYINT(1) NOT NULL DEFAULT 0
    COMMENT '代理能力位:超管控制某代理能否配置/使用站群;0=未授权(默认) 1=授权;仅 org_type=agent 有意义(迁移0166)'
    AFTER wechat_mp_agent_enabled;
