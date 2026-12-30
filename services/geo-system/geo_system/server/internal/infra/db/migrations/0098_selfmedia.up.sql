-- 自媒体发文功能:权限位 + 交互式登录会话表。
--
-- 复用既有 platform_accounts(账号 + 加密 cookies)与 publish_records(发布记录/任务队列),
-- 故本迁移不新建账号/记录表,只加两列权限位 + 一张登录会话表。
--
-- 权限模型(与 metric_enabled / node_deploy_enabled 同构):
--   selfmedia_enabled        逐企业开关;0=关闭(默认) 1=开启;
--                            超管对「直属客户」控制、代理对「旗下客户」控制。
--   selfmedia_agent_enabled  代理能力位;0=未授权(默认) 1=已授权;仅 org_type='agent' 有意义;
--                            超管授权后该代理才能为旗下客户开启 selfmedia_enabled,
--                            其代理端菜单/接口才放行(未授权则隐藏 + 接口 403)。
ALTER TABLE `organizations`
  ADD COLUMN `selfmedia_enabled` TINYINT NOT NULL DEFAULT 0
    COMMENT '自媒体发文逐企业开关;0=关闭 1=开启' AFTER `metric_enabled`,
  ADD COLUMN `selfmedia_agent_enabled` TINYINT NOT NULL DEFAULT 0
    COMMENT '自媒体发文代理能力位;0=未授权 1=已授权;仅 org_type=agent 有意义' AFTER `node_deploy_enabled`;

-- 自媒体交互式登录会话:用户在 viewer 里自助登录平台(类似 AI 测评),
-- 登录成功后把 cookies 落 platform_accounts。worker 跑完即终态,行可长期留存供审计。
CREATE TABLE `selfmedia_login_sessions` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `tenant_id` BIGINT UNSIGNED NOT NULL,
  `platform_code` VARCHAR(40) NOT NULL,
  `account_id` BIGINT UNSIGNED NOT NULL DEFAULT 0 COMMENT '登录成功后写入的 platform_accounts.id',
  `status` VARCHAR(20) NOT NULL DEFAULT 'waiting' COMMENT 'waiting/success/failed/expired/cancelled',
  `phase` VARCHAR(32) NOT NULL DEFAULT 'interactive_login' COMMENT 'interactive_login/finalizing',
  `note` VARCHAR(500) NOT NULL DEFAULT '' COMMENT '失败原因;成功为空',
  `manual_confirm` TINYINT NOT NULL DEFAULT 0 COMMENT '用户点「我已完成登录」=1,worker 据此收尾',
  `expires_at` TIMESTAMP NULL DEFAULT NULL,
  `worker_id` VARCHAR(64) NOT NULL DEFAULT '',
  `created_by` BIGINT UNSIGNED NOT NULL DEFAULT 0,
  `created_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  `updated_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
  PRIMARY KEY (`id`),
  KEY `idx_tenant_status` (`tenant_id`, `status`, `created_at`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci COMMENT='自媒体交互式登录会话';
