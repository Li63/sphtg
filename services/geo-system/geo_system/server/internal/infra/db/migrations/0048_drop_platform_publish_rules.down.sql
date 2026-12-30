-- 0048_drop_platform_publish_rules.down.sql
-- 结构性回滚:重建 platform_publish_rules 表(DDL 取自 0004_geo_extensions)。
-- 注意:0029/0031/0037-0047 灌入的基线规则与浏览器步骤 seed 数据无法在此自动恢复,
-- 如需完整回到旧的"平台规则发文",请从备份恢复数据,或重跑相应 seed 迁移。
CREATE TABLE IF NOT EXISTS `platform_publish_rules` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `platform_code` VARCHAR(40) NOT NULL,
  `platform_name` VARCHAR(120) NOT NULL,
  `publish_kind` VARCHAR(20) NOT NULL DEFAULT 'browser' COMMENT 'browser/api',
  `api_endpoint` VARCHAR(500) NOT NULL DEFAULT '',
  `api_method` VARCHAR(10) NOT NULL DEFAULT 'POST',
  `api_auth` JSON NULL COMMENT 'auth 配置(api_key 字段名/header 名等)',
  `api_async` TINYINT(1) NOT NULL DEFAULT 0 COMMENT '0=同步,1=异步(需 fetch_url 拉结果)',
  `api_fetch_url` VARCHAR(500) NOT NULL DEFAULT '' COMMENT '异步:获取发布结果的 URL 模板',
  `browser_steps` JSON NULL COMMENT '浏览器自动模拟步骤数组',
  `health_check` JSON NULL COMMENT '账号活性检测脚本',
  `extract_url` JSON NULL COMMENT '抓取发布后链接的规则',
  `allow_user_account` TINYINT(1) NOT NULL DEFAULT 1 COMMENT '是否允许企业自加账号',
  `enabled` TINYINT(1) NOT NULL DEFAULT 1,
  `created_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  `updated_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
  PRIMARY KEY (`id`),
  UNIQUE KEY `uk_platform` (`platform_code`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci COMMENT='平台发布规则';
