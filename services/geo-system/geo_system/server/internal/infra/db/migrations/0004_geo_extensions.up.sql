-- ============================================================================
-- 0004 · 元序界 GEO 扩展(企业认证 + 关键词矩阵 + 转化目标 + 媒体库 +
--                       自动任务模板 + 代理池 + 平台规则 + 账号审核)
--
-- 本迁移把第二阶段需要的新业务领域全部建表,后续 service / handler 跟进。
--
-- 约定:
--   - 所有业务表都带 tenant_id(0=平台公共,>0=企业)
--   - 软删 deleted_at 用于关键资源
--   - JSON 字段保留扩展余地(平台规则、审核 payload 等)
-- ============================================================================

-- ─── 1. organizations 扩展:Logo / 联系信息 / 认证审核备注 ──────────────────

ALTER TABLE `organizations`
  ADD COLUMN `logo_url` VARCHAR(500) NOT NULL DEFAULT '' AFTER `display_name`,
  ADD COLUMN `contact_email` VARCHAR(120) NOT NULL DEFAULT '' AFTER `description`,
  ADD COLUMN `contact_phone` VARCHAR(40) NOT NULL DEFAULT '' AFTER `contact_email`,
  ADD COLUMN `cert_submitted_at` TIMESTAMP NULL DEFAULT NULL AFTER `cert_payload`,
  ADD COLUMN `cert_reviewed_at` TIMESTAMP NULL DEFAULT NULL AFTER `cert_submitted_at`,
  ADD COLUMN `cert_reviewer_id` BIGINT UNSIGNED NOT NULL DEFAULT 0 AFTER `cert_reviewed_at`,
  ADD COLUMN `cert_review_note` VARCHAR(500) NOT NULL DEFAULT '' AFTER `cert_reviewer_id`;

-- ─── 2. 关键词矩阵(主词/副词 + 覆盖度) ─────────────────────────────────────

CREATE TABLE `keyword_targets` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `tenant_id` BIGINT UNSIGNED NOT NULL,
  `name` VARCHAR(200) NOT NULL,
  `kind` VARCHAR(20) NOT NULL DEFAULT 'main' COMMENT 'main/sub',
  `target_count` INT UNSIGNED NOT NULL DEFAULT 1000 COMMENT '覆盖目标',
  `published_count` INT UNSIGNED NOT NULL DEFAULT 0 COMMENT '已发布累计',
  `tags` JSON NULL,
  `created_by` BIGINT UNSIGNED NOT NULL DEFAULT 0,
  `created_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  `updated_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
  `deleted_at` TIMESTAMP NULL DEFAULT NULL,
  PRIMARY KEY (`id`),
  UNIQUE KEY `uk_tenant_name_alive` (`tenant_id`, `name`, `deleted_at`),
  KEY `idx_tenant_kind` (`tenant_id`, `kind`, `deleted_at`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci COMMENT='关键词矩阵';

-- ─── 3. 转化目标(每企业最多 10 条) ─────────────────────────────────────────

CREATE TABLE `conversion_goals` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `tenant_id` BIGINT UNSIGNED NOT NULL,
  `name` VARCHAR(120) NOT NULL,
  `description` VARCHAR(500) NOT NULL DEFAULT '',
  `sort_order` INT NOT NULL DEFAULT 0,
  `created_by` BIGINT UNSIGNED NOT NULL DEFAULT 0,
  `created_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  `updated_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
  `deleted_at` TIMESTAMP NULL DEFAULT NULL,
  PRIMARY KEY (`id`),
  UNIQUE KEY `uk_tenant_name_alive` (`tenant_id`, `name`, `deleted_at`),
  KEY `idx_tenant_sort` (`tenant_id`, `sort_order`, `deleted_at`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci COMMENT='转化目标(每企业 ≤10 条)';

-- ─── 4. 媒体库(企业的图片/文档统一存放) ────────────────────────────────────

CREATE TABLE `media_items` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `tenant_id` BIGINT UNSIGNED NOT NULL,
  `kind` VARCHAR(20) NOT NULL DEFAULT 'image' COMMENT 'image/document/video',
  `name` VARCHAR(200) NOT NULL,
  `url` VARCHAR(500) NOT NULL,
  `thumb_url` VARCHAR(500) NOT NULL DEFAULT '',
  `mime` VARCHAR(80) NOT NULL DEFAULT '',
  `size_bytes` BIGINT UNSIGNED NOT NULL DEFAULT 0,
  `source` VARCHAR(40) NOT NULL DEFAULT 'upload' COMMENT 'upload/ai_generated/import',
  `prompt` MEDIUMTEXT NULL COMMENT 'AI 生成时的提示词快照',
  `tags` JSON NULL,
  `extra` JSON NULL,
  `created_by` BIGINT UNSIGNED NOT NULL DEFAULT 0,
  `created_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  `updated_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
  `deleted_at` TIMESTAMP NULL DEFAULT NULL,
  PRIMARY KEY (`id`),
  KEY `idx_tenant_kind` (`tenant_id`, `kind`, `deleted_at`),
  KEY `idx_tenant_source` (`tenant_id`, `source`, `created_at`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci COMMENT='媒体库';

-- ─── 5. 自动任务模板("生成+发布"预设) ──────────────────────────────────────

CREATE TABLE `automation_templates` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `tenant_id` BIGINT UNSIGNED NOT NULL,
  `name` VARCHAR(200) NOT NULL,
  `description` VARCHAR(500) NOT NULL DEFAULT '',
  `keyword_group_id` BIGINT UNSIGNED NOT NULL DEFAULT 0,
  `keyword_target_ids` JSON NULL,
  `prompt_template_ids` JSON NULL,
  `conversion_goal_ids` JSON NULL,
  `provider_id` BIGINT UNSIGNED NOT NULL DEFAULT 0,
  `model_snapshot` VARCHAR(120) NOT NULL DEFAULT '',
  `target_platforms` JSON NULL COMMENT '目标平台 code 数组',
  `target_account_ids` JSON NULL COMMENT '目标平台账号 ID 数组',
  `publish_mode` VARCHAR(20) NOT NULL DEFAULT 'manual' COMMENT 'manual/auto',
  `schedule_cron` VARCHAR(80) NOT NULL DEFAULT '' COMMENT '空=只触发一次,非空=cron',
  `review_status` VARCHAR(20) NOT NULL DEFAULT 'pending' COMMENT 'pending/approved/rejected',
  `review_note` VARCHAR(500) NOT NULL DEFAULT '',
  `reviewed_by` BIGINT UNSIGNED NOT NULL DEFAULT 0,
  `reviewed_at` TIMESTAMP NULL DEFAULT NULL,
  `enabled` TINYINT(1) NOT NULL DEFAULT 0,
  `last_run_at` TIMESTAMP NULL DEFAULT NULL,
  `created_by` BIGINT UNSIGNED NOT NULL DEFAULT 0,
  `created_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  `updated_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
  `deleted_at` TIMESTAMP NULL DEFAULT NULL,
  PRIMARY KEY (`id`),
  KEY `idx_tenant_review` (`tenant_id`, `review_status`, `enabled`, `deleted_at`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci COMMENT='自动任务模板';

-- ─── 6. 代理池 + 账号→代理 IP 绑定 ─────────────────────────────────────────

CREATE TABLE `proxy_pool` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `ip` VARCHAR(45) NOT NULL,
  `port` INT UNSIGNED NOT NULL,
  `username` VARCHAR(120) NOT NULL DEFAULT '',
  `password_cipher` TEXT NOT NULL,
  `protocol` VARCHAR(20) NOT NULL DEFAULT 'http' COMMENT 'http/https/socks5',
  `location` VARCHAR(120) NOT NULL DEFAULT '',
  `expires_at` TIMESTAMP NULL DEFAULT NULL,
  `last_check_at` TIMESTAMP NULL DEFAULT NULL,
  `last_check_latency_ms` INT NOT NULL DEFAULT 0,
  `last_check_note` VARCHAR(500) NOT NULL DEFAULT '',
  `status` VARCHAR(20) NOT NULL DEFAULT 'unknown' COMMENT 'unknown/healthy/failed/expired',
  `enabled` TINYINT(1) NOT NULL DEFAULT 1,
  `created_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  `updated_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
  `deleted_at` TIMESTAMP NULL DEFAULT NULL,
  PRIMARY KEY (`id`),
  UNIQUE KEY `uk_ip_port_user` (`ip`, `port`, `username`),
  KEY `idx_status_enabled` (`status`, `enabled`, `deleted_at`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci COMMENT='代理池';

CREATE TABLE `proxy_assignments` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `platform_code` VARCHAR(40) NOT NULL,
  `account_id` BIGINT UNSIGNED NOT NULL,
  `proxy_id` BIGINT UNSIGNED NOT NULL,
  `assigned_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  `note` VARCHAR(200) NOT NULL DEFAULT '',
  PRIMARY KEY (`id`),
  -- 同一平台+账号唯一绑定;不同平台/不同账号可重用同一 proxy(由应用层落地"同平台不同账号不重复"规则)
  UNIQUE KEY `uk_account` (`platform_code`, `account_id`),
  KEY `idx_proxy` (`proxy_id`),
  KEY `idx_platform_proxy` (`platform_code`, `proxy_id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci COMMENT='平台账号到代理 IP 的绑定';

-- ─── 7. 平台发布规则 + 平台账号扩展(审核/池标志) ───────────────────────────

CREATE TABLE `platform_publish_rules` (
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

ALTER TABLE `platform_accounts`
  ADD COLUMN `is_public_pool` TINYINT(1) NOT NULL DEFAULT 0 COMMENT '1=平台维护的公共账号' AFTER `account_name`,
  ADD COLUMN `publish_kind` VARCHAR(20) NOT NULL DEFAULT 'browser' COMMENT 'browser/api,冗余加速' AFTER `is_public_pool`;

-- ─── 8. 发布记录扩展:审核 + 关联自动任务 ──────────────────────────────────

ALTER TABLE `publish_records`
  ADD COLUMN `review_status` VARCHAR(20) NOT NULL DEFAULT 'auto_approved'
      COMMENT 'auto_approved/pending/approved/rejected' AFTER `status`,
  ADD COLUMN `review_note` VARCHAR(500) NOT NULL DEFAULT '' AFTER `review_status`,
  ADD COLUMN `reviewed_by` BIGINT UNSIGNED NOT NULL DEFAULT 0 AFTER `review_note`,
  ADD COLUMN `reviewed_at` TIMESTAMP NULL DEFAULT NULL AFTER `reviewed_by`,
  ADD COLUMN `automation_template_id` BIGINT UNSIGNED NOT NULL DEFAULT 0 AFTER `reviewed_at`,
  ADD COLUMN `proxy_id` BIGINT UNSIGNED NOT NULL DEFAULT 0 AFTER `automation_template_id`,
  ADD KEY `idx_review` (`tenant_id`, `review_status`, `created_at`);
