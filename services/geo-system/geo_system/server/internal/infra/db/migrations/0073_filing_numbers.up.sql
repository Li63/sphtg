-- ============================================================================
-- 0073 · 备案号(ICP / 公安网备)分层配置。
--
-- 展示按访问域名归属解析:企业自有已验证域名→企业(sites)备案;代理白标已验证域名/子域名→
-- 代理(agent_brandings)备案;平台默认域名→平台(system_settings.general)备案(见 0073 无关,
-- 平台值由 systemsettings RegisterDefaults 自动补)。
--
-- sites.icp_number 已存在(0006 建表),这里只补 sites.gongan_beian;
-- agent_brandings 两列都新增。公安网备号文字较短(如「京公网安备 11010802012345号」),64 足够。
-- ============================================================================
ALTER TABLE `agent_brandings`
  ADD COLUMN `icp_number` VARCHAR(64) NOT NULL DEFAULT ''
    COMMENT '代理 ICP 备案号(代理白标域名访问时展示)' AFTER `custom_domain`,
  ADD COLUMN `gongan_beian` VARCHAR(64) NOT NULL DEFAULT ''
    COMMENT '代理公安网备号(代理白标域名访问时展示)' AFTER `icp_number`;

ALTER TABLE `sites`
  ADD COLUMN `gongan_beian` VARCHAR(64) NOT NULL DEFAULT ''
    COMMENT '企业公安网备号(企业自有域名访问其 AI 官网时展示)' AFTER `icp_number`;
