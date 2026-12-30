-- Compatibility migration retained after the self-media workflow code rollback.
-- The legacy application does not read these tables, but installations already
-- migrated to version 209 require the migration definition to remain present.
CREATE TABLE IF NOT EXISTS `selfmedia_workflow_versions` (
  `id` BIGINT NOT NULL AUTO_INCREMENT,
  `platform_code` VARCHAR(40) NOT NULL,
  `workflow_version` VARCHAR(80) NOT NULL,
  `base_version` VARCHAR(80) NOT NULL DEFAULT '',
  `page_fingerprint` JSON NULL,
  `selector_overrides` JSON NULL,
  `manifest_json` JSON NOT NULL,
  `source` VARCHAR(30) NOT NULL DEFAULT 'bundled',
  `status` VARCHAR(30) NOT NULL DEFAULT 'stable',
  `created_at` DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  PRIMARY KEY (`id`),
  UNIQUE KEY `uk_selfmedia_workflow_version` (`platform_code`, `workflow_version`),
  KEY `idx_selfmedia_workflow_status` (`platform_code`, `status`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS `selfmedia_workflow_states` (
  `platform_code` VARCHAR(40) NOT NULL,
  `active_version` VARCHAR(80) NOT NULL,
  `stable_version` VARCHAR(80) NOT NULL,
  `previous_stable_version` VARCHAR(80) NOT NULL DEFAULT '',
  `candidate_version` VARCHAR(80) NOT NULL DEFAULT '',
  `structural_failure_count` INT NOT NULL DEFAULT 0,
  `updated_at` DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  PRIMARY KEY (`platform_code`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS `selfmedia_workflow_validation_runs` (
  `id` BIGINT NOT NULL AUTO_INCREMENT,
  `platform_code` VARCHAR(40) NOT NULL,
  `workflow_version` VARCHAR(80) NOT NULL,
  `run_id` VARCHAR(80) NOT NULL,
  `browser_session_id` VARCHAR(120) NOT NULL,
  `passed` TINYINT(1) NOT NULL DEFAULT 0,
  `reached_final_submit` TINYINT(1) NOT NULL DEFAULT 0,
  `evidence` JSON NULL,
  `created_at` DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  PRIMARY KEY (`id`),
  UNIQUE KEY `uk_selfmedia_workflow_validation_run` (`platform_code`, `workflow_version`, `run_id`),
  KEY `idx_selfmedia_workflow_validation_gate` (`platform_code`, `workflow_version`, `passed`, `browser_session_id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

INSERT INTO `selfmedia_workflow_states`
  (`platform_code`, `active_version`, `stable_version`, `previous_stable_version`, `candidate_version`, `structural_failure_count`)
VALUES
  ('baijiahao','1.0.0','1.0.0','','',0), ('toutiao','1.0.0','1.0.0','','',0),
  ('zhihu','1.0.0','1.0.0','','',0), ('csdn','1.0.0','1.0.0','','',0),
  ('weixin_mp','1.0.0','1.0.0','','',0), ('xiaohongshu','1.0.0','1.0.0','','',0),
  ('smzdm','1.0.0','1.0.0','','',0), ('qiehao','1.0.0','1.0.0','','',0),
  ('douyin','1.0.0','1.0.0','','',0), ('douyin_article','1.0.0','1.0.0','','',0),
  ('jianshu','1.0.0','1.0.0','','',0), ('sohu','1.0.0','1.0.0','','',0),
  ('netease','1.0.0','1.0.0','','',0), ('bilibili','1.0.0','1.0.0','','',0),
  ('taojianghu','1.0.0','1.0.0','','',0), ('eastmoney','1.0.0','1.0.0','','',0),
  ('topnews','1.0.0','1.0.0','','',0), ('lieju','1.0.0','1.0.0','','',0),
  ('yidian','1.0.0','1.0.0','','',0)
ON DUPLICATE KEY UPDATE `platform_code` = VALUES(`platform_code`);

INSERT INTO `selfmedia_workflow_versions`
  (`platform_code`, `workflow_version`, `manifest_json`, `source`, `status`)
SELECT `platform_code`, '1.0.0', JSON_OBJECT('platform_code', `platform_code`, 'workflow_version', '1.0.0'), 'bundled', 'stable'
FROM `selfmedia_workflow_states`
ON DUPLICATE KEY UPDATE `platform_code` = VALUES(`platform_code`);
