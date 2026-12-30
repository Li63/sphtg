ALTER TABLE `automation_templates`
  DROP COLUMN `custom_sites`;

ALTER TABLE `organizations`
  DROP COLUMN `custom_site_agent_enabled`,
  DROP COLUMN `custom_site_limit`,
  DROP COLUMN `custom_site_enabled`;

DROP TABLE IF EXISTS `custom_site_configs`;
