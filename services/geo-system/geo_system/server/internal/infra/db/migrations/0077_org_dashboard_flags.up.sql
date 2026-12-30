-- 企业「AI 数据看板」:逐企业开关 + 真假数据百分比 + 公开分享 token。超管与代理均可逐企业控制。
-- 看板不进企业自己的 portal,而是开启后生成一个无需登录的公开分享链接(/ai-report?code=<token>)。
--   dashboard_enabled      0=关闭(默认) 1=开启
--   dashboard_fake_ratio   0-100;0=全真实,100=全亮眼虚构;真实面板按比例向上美化,空面板按比例虚构填充
--   dashboard_share_token  公开分享链接的不可猜 token;首次开启时生成,稳定不变(关再开仍复用旧链接)
ALTER TABLE `organizations`
  ADD COLUMN `dashboard_enabled` TINYINT NOT NULL DEFAULT 0
    COMMENT '企业AI数据看板开关;0=关闭 1=开启;由超管/代理逐企业控制' AFTER `node_deploy_enabled`,
  ADD COLUMN `dashboard_fake_ratio` TINYINT NOT NULL DEFAULT 0
    COMMENT '看板真假数据百分比 0-100;0=全真实 100=全亮眼虚构' AFTER `dashboard_enabled`,
  ADD COLUMN `dashboard_share_token` VARCHAR(64) NOT NULL DEFAULT ''
    COMMENT '看板公开分享链接 token;开启时生成,公开页 /ai-report?code=<token> 据此取数据' AFTER `dashboard_fake_ratio`;

CREATE INDEX `idx_org_dashboard_share_token` ON `organizations` (`dashboard_share_token`);
