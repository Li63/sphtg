-- ============================================================================
-- 0003 · organizations 加服务时限
--
-- service_plan       套餐名(trial / basic / pro / enterprise),由超管管理
-- service_started_at 服务起始时间(可选,运营记录用)
-- service_expires_at 服务到期时间(NULL = 不限期);portal 登录中间件检查此字段
-- ============================================================================

ALTER TABLE `organizations`
  ADD COLUMN `service_plan` VARCHAR(40) NOT NULL DEFAULT 'trial' AFTER `cert_status`,
  ADD COLUMN `service_started_at` TIMESTAMP NULL DEFAULT NULL AFTER `service_plan`,
  ADD COLUMN `service_expires_at` TIMESTAMP NULL DEFAULT NULL AFTER `service_started_at`;

-- 已存在的企业:默认给 90 天试用期,服务起始时间 = 创建时间
UPDATE `organizations`
SET `service_started_at` = `created_at`,
    `service_expires_at` = DATE_ADD(`created_at`, INTERVAL 90 DAY)
WHERE `service_expires_at` IS NULL;
