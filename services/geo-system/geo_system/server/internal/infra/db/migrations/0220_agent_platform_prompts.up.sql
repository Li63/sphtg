ALTER TABLE organizations
  ADD COLUMN agent_platform_prompts_enabled TINYINT(1) NOT NULL DEFAULT 1
  COMMENT '代理旗下企业使用平台公共提示词总闸;默认开启';
