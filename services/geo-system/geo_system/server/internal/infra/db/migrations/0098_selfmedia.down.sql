DROP TABLE IF EXISTS `selfmedia_login_sessions`;

ALTER TABLE `organizations`
  DROP COLUMN `selfmedia_agent_enabled`,
  DROP COLUMN `selfmedia_enabled`;
