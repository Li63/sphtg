-- ============================================================================
-- 0001 · 初始 schema(15 张核心表)
--
-- 设计原则:
--   - 主键: BIGINT UNSIGNED AUTO_INCREMENT
--   - 字符集: utf8mb4 / utf8mb4_unicode_ci
--   - 时间: TIMESTAMP DEFAULT CURRENT_TIMESTAMP
--   - 多租户: 业务表都带 tenant_id (0 = 平台级,>0 = 企业级)
--   - 加密字段: 命名 *_cipher,base64(nonce||ct||tag)
--   - 软删: 关键表用 deleted_at; 普通表硬删
--   - MySQL 5.7+ 兼容(用了 JSON 列,5.7.8+ 起支持)
-- ============================================================================

-- ─── 平台运营 ───────────────────────────────────────────────────────────────

CREATE TABLE `setup_state` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `installed` TINYINT(1) NOT NULL DEFAULT 0,
  `version_at_install` VARCHAR(40) NOT NULL DEFAULT '',
  `installed_at` TIMESTAMP NULL DEFAULT NULL,
  `created_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  `updated_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
  PRIMARY KEY (`id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci COMMENT='安装状态(单行)';

CREATE TABLE `system_settings` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `category` VARCHAR(40) NOT NULL DEFAULT '' COMMENT 'general/security/llm/...',
  `setting_key` VARCHAR(80) NOT NULL,
  `setting_value` TEXT NOT NULL,
  `description` VARCHAR(200) NOT NULL DEFAULT '',
  `created_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  `updated_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
  PRIMARY KEY (`id`),
  UNIQUE KEY `uk_category_key` (`category`, `setting_key`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci COMMENT='系统级 KV 配置';

CREATE TABLE `admin_audit_logs` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `admin_user_id` BIGINT UNSIGNED NOT NULL,
  `action` VARCHAR(60) NOT NULL COMMENT 'create_org/suspend_user/update_setting/...',
  `target_type` VARCHAR(40) NOT NULL DEFAULT '',
  `target_id` BIGINT UNSIGNED NOT NULL DEFAULT 0,
  `target_tenant_id` BIGINT UNSIGNED NOT NULL DEFAULT 0,
  `ip` VARCHAR(45) NOT NULL DEFAULT '',
  `user_agent` VARCHAR(500) NOT NULL DEFAULT '',
  `request_method` VARCHAR(10) NOT NULL DEFAULT '',
  `request_path` VARCHAR(500) NOT NULL DEFAULT '',
  `request_body` JSON NULL,
  `response_status` INT NOT NULL DEFAULT 0,
  `created_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  PRIMARY KEY (`id`),
  KEY `idx_admin_time` (`admin_user_id`, `created_at`),
  KEY `idx_target_tenant` (`target_tenant_id`, `created_at`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci COMMENT='超管审计日志';

-- ─── 租户/用户 ──────────────────────────────────────────────────────────────

CREATE TABLE `organizations` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `name` VARCHAR(120) NOT NULL,
  `display_name` VARCHAR(120) NOT NULL DEFAULT '',
  `industry` VARCHAR(60) NOT NULL DEFAULT '',
  `description` VARCHAR(500) NOT NULL DEFAULT '',
  `status` TINYINT(1) NOT NULL DEFAULT 1 COMMENT '1=active 0=suspended',
  `cert_status` VARCHAR(20) NOT NULL DEFAULT 'unverified' COMMENT 'unverified/pending/verified/rejected',
  `cert_payload` JSON NULL,
  `created_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  `updated_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
  `deleted_at` TIMESTAMP NULL DEFAULT NULL,
  PRIMARY KEY (`id`),
  -- 复合 UK 含 deleted_at:MySQL 唯一索引里 NULL 不参与重复判定,
  -- 因此"未删除的同名"仍能去重,软删后可重用同名。
  UNIQUE KEY `uk_name_alive` (`name`, `deleted_at`),
  KEY `idx_status` (`status`, `deleted_at`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci COMMENT='企业/租户';

CREATE TABLE `users` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `tenant_id` BIGINT UNSIGNED NOT NULL DEFAULT 0 COMMENT '0=平台级超管,>0=企业用户',
  `username` VARCHAR(80) NOT NULL,
  `email` VARCHAR(120) NOT NULL DEFAULT '',
  `phone` VARCHAR(40) NOT NULL DEFAULT '',
  `password_hash` VARCHAR(120) NOT NULL,
  `role` VARCHAR(20) NOT NULL COMMENT 'super_admin/org_admin/org_user',
  `display_name` VARCHAR(120) NOT NULL DEFAULT '',
  `avatar_url` VARCHAR(255) NOT NULL DEFAULT '',
  `status` TINYINT(1) NOT NULL DEFAULT 1,
  `last_login_at` TIMESTAMP NULL DEFAULT NULL,
  `last_login_ip` VARCHAR(45) NOT NULL DEFAULT '',
  `created_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  `updated_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
  `deleted_at` TIMESTAMP NULL DEFAULT NULL,
  PRIMARY KEY (`id`),
  -- 同 organizations:把 deleted_at 纳入 UK,允许软删后重用 username。
  UNIQUE KEY `uk_tenant_username_alive` (`tenant_id`, `username`, `deleted_at`),
  KEY `idx_tenant_role` (`tenant_id`, `role`),
  KEY `idx_email` (`email`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci COMMENT='用户(三角色)';

CREATE TABLE `user_login_history` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `user_id` BIGINT UNSIGNED NOT NULL,
  `tenant_id` BIGINT UNSIGNED NOT NULL DEFAULT 0,
  `ip` VARCHAR(45) NOT NULL DEFAULT '',
  `user_agent` VARCHAR(500) NOT NULL DEFAULT '',
  `result` VARCHAR(20) NOT NULL DEFAULT 'success' COMMENT 'success/fail',
  `fail_reason` VARCHAR(100) NOT NULL DEFAULT '',
  `created_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  PRIMARY KEY (`id`),
  KEY `idx_user_time` (`user_id`, `created_at`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci COMMENT='登录历史';

-- ─── AI Provider / 提示词 ─────────────────────────────────────────────────

CREATE TABLE `api_providers` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `tenant_id` BIGINT UNSIGNED NOT NULL DEFAULT 0 COMMENT '0=平台默认池,>0=租户自配',
  `kind` VARCHAR(20) NOT NULL COMMENT 'llm/embedding/vision/image',
  `name` VARCHAR(120) NOT NULL,
  `driver` VARCHAR(40) NOT NULL COMMENT 'openai/anthropic/qwen/...',
  `base_url` VARCHAR(255) NOT NULL DEFAULT '',
  `api_key_cipher` TEXT NOT NULL,
  `model` VARCHAR(120) NOT NULL DEFAULT '',
  `enabled` TINYINT(1) NOT NULL DEFAULT 1,
  `priority` INT NOT NULL DEFAULT 100,
  `extra` JSON NULL,
  `created_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  `updated_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
  PRIMARY KEY (`id`),
  KEY `idx_tenant_kind_enabled` (`tenant_id`, `kind`, `enabled`, `priority`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci COMMENT='LLM/embedding 等 provider';

CREATE TABLE `prompt_templates` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `tenant_id` BIGINT UNSIGNED NOT NULL DEFAULT 0 COMMENT '0=系统级共享模板,>0=租户私有',
  `code` VARCHAR(80) NOT NULL DEFAULT '' COMMENT '系统模板的稳定标识(如 article_main_v1)',
  `name` VARCHAR(120) NOT NULL,
  `category` VARCHAR(40) NOT NULL DEFAULT '' COMMENT 'article/qa/sns/...',
  `content` MEDIUMTEXT NOT NULL,
  `variables` JSON NULL COMMENT '占位符定义:[{name,default,desc}]',
  `description` VARCHAR(500) NOT NULL DEFAULT '',
  `is_system` TINYINT(1) NOT NULL DEFAULT 0 COMMENT '系统内置(不可删)',
  `enabled` TINYINT(1) NOT NULL DEFAULT 1,
  `version` INT NOT NULL DEFAULT 1,
  `created_by` BIGINT UNSIGNED NOT NULL DEFAULT 0,
  `created_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  `updated_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
  `deleted_at` TIMESTAMP NULL DEFAULT NULL,
  PRIMARY KEY (`id`),
  KEY `idx_tenant_category` (`tenant_id`, `category`, `enabled`, `deleted_at`),
  KEY `idx_code` (`code`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci COMMENT='提示词模板';

-- ─── 知识库 / 关键词 ────────────────────────────────────────────────────────

CREATE TABLE `knowledge_items` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `tenant_id` BIGINT UNSIGNED NOT NULL COMMENT '按企业隔离;不允许 0',
  `title` VARCHAR(200) NOT NULL,
  `content` MEDIUMTEXT NOT NULL,
  `content_type` VARCHAR(20) NOT NULL DEFAULT 'markdown' COMMENT 'markdown/plain/html',
  `source` VARCHAR(200) NOT NULL DEFAULT '' COMMENT '原始来源 URL/文件名',
  `tags` JSON NULL,
  `chunk_count` INT NOT NULL DEFAULT 0 COMMENT '已 chunk 入向量库的分片数',
  `embedding_status` VARCHAR(20) NOT NULL DEFAULT 'pending' COMMENT 'pending/processing/ready/failed',
  `embedding_error` VARCHAR(500) NOT NULL DEFAULT '',
  `embedded_at` TIMESTAMP NULL DEFAULT NULL,
  `created_by` BIGINT UNSIGNED NOT NULL DEFAULT 0,
  `created_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  `updated_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
  `deleted_at` TIMESTAMP NULL DEFAULT NULL,
  PRIMARY KEY (`id`),
  KEY `idx_tenant_status` (`tenant_id`, `embedding_status`, `deleted_at`),
  KEY `idx_tenant_updated` (`tenant_id`, `updated_at`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci COMMENT='企业知识库条目';

CREATE TABLE `knowledge_chunks` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `tenant_id` BIGINT UNSIGNED NOT NULL,
  `item_id` BIGINT UNSIGNED NOT NULL,
  `chunk_index` INT NOT NULL,
  `content` TEXT NOT NULL,
  `token_count` INT NOT NULL DEFAULT 0,
  `vector_ref` VARCHAR(80) NOT NULL DEFAULT '' COMMENT 'chromem 里的 id',
  `created_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  PRIMARY KEY (`id`),
  -- 同一条 item 的 chunk_index 必须唯一(重新 embed 前需先 DELETE,否则 INSERT 冲突暴露脏数据)。
  UNIQUE KEY `uk_item_chunk` (`item_id`, `chunk_index`),
  KEY `idx_tenant` (`tenant_id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci COMMENT='知识库分片(向量本身在 chromem)';

CREATE TABLE `keyword_groups` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `tenant_id` BIGINT UNSIGNED NOT NULL,
  `name` VARCHAR(120) NOT NULL,
  `primary_keywords` JSON NULL COMMENT '主关键词列表',
  `sub_keywords` JSON NULL COMMENT '次关键词列表',
  `combine_mode` VARCHAR(20) NOT NULL DEFAULT 'cartesian' COMMENT 'cartesian/paired/random',
  `description` VARCHAR(500) NOT NULL DEFAULT '',
  `created_by` BIGINT UNSIGNED NOT NULL DEFAULT 0,
  `created_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  `updated_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
  `deleted_at` TIMESTAMP NULL DEFAULT NULL,
  PRIMARY KEY (`id`),
  KEY `idx_tenant` (`tenant_id`, `deleted_at`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci COMMENT='关键词组';

CREATE TABLE `keyword_dictionary` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `tenant_id` BIGINT UNSIGNED NOT NULL,
  `term` VARCHAR(120) NOT NULL,
  `category` VARCHAR(40) NOT NULL DEFAULT '' COMMENT 'industry/product/brand/...',
  `synonyms` JSON NULL,
  `description` VARCHAR(500) NOT NULL DEFAULT '',
  `created_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  `updated_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
  PRIMARY KEY (`id`),
  UNIQUE KEY `uk_tenant_term` (`tenant_id`, `term`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci COMMENT='企业词典';

-- ─── 文章 / 生成 / 发布 ──────────────────────────────────────────────────

CREATE TABLE `batch_tasks` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `tenant_id` BIGINT UNSIGNED NOT NULL,
  `name` VARCHAR(200) NOT NULL,
  `keyword_group_id` BIGINT UNSIGNED NOT NULL DEFAULT 0,
  `prompt_template_ids` JSON NULL,
  `provider_id` BIGINT UNSIGNED NOT NULL DEFAULT 0 COMMENT '指定 LLM provider;0=按 priority 选',
  `model` VARCHAR(120) NOT NULL DEFAULT '' COMMENT '空=用 provider 默认',
  `total` INT NOT NULL DEFAULT 0,
  `succeeded` INT NOT NULL DEFAULT 0,
  `failed` INT NOT NULL DEFAULT 0,
  `status` VARCHAR(20) NOT NULL DEFAULT 'pending' COMMENT 'pending/running/done/failed/canceled',
  `started_at` TIMESTAMP NULL DEFAULT NULL,
  `finished_at` TIMESTAMP NULL DEFAULT NULL,
  `created_by` BIGINT UNSIGNED NOT NULL DEFAULT 0,
  `created_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  `updated_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
  PRIMARY KEY (`id`),
  KEY `idx_tenant_status` (`tenant_id`, `status`, `created_at`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci COMMENT='批量生成任务';

CREATE TABLE `articles` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `tenant_id` BIGINT UNSIGNED NOT NULL,
  `batch_task_id` BIGINT UNSIGNED NOT NULL DEFAULT 0 COMMENT '批量生成的归属;0=单篇',
  `title` VARCHAR(200) NOT NULL,
  `content` MEDIUMTEXT NOT NULL,
  `content_md` MEDIUMTEXT NOT NULL,
  `summary` VARCHAR(500) NOT NULL DEFAULT '',
  `cover_url` VARCHAR(255) NOT NULL DEFAULT '',
  `keywords` JSON NULL,
  `prompt_snapshot` MEDIUMTEXT NOT NULL COMMENT '生成时使用的完整 prompt',
  `provider_id` BIGINT UNSIGNED NOT NULL DEFAULT 0,
  `model_snapshot` VARCHAR(120) NOT NULL DEFAULT '',
  `token_prompt` INT NOT NULL DEFAULT 0,
  `token_completion` INT NOT NULL DEFAULT 0,
  `status` VARCHAR(20) NOT NULL DEFAULT 'draft' COMMENT 'draft/reviewing/approved/rejected/published',
  `reviewed_by` BIGINT UNSIGNED NOT NULL DEFAULT 0,
  `reviewed_at` TIMESTAMP NULL DEFAULT NULL,
  `review_note` VARCHAR(500) NOT NULL DEFAULT '',
  `generated_at` TIMESTAMP NULL DEFAULT NULL,
  `created_by` BIGINT UNSIGNED NOT NULL DEFAULT 0,
  `created_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  `updated_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
  `deleted_at` TIMESTAMP NULL DEFAULT NULL,
  PRIMARY KEY (`id`),
  KEY `idx_tenant_status` (`tenant_id`, `status`, `created_at`),
  KEY `idx_batch` (`batch_task_id`, `status`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci COMMENT='文章(三段状态机)';

CREATE TABLE `platform_accounts` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `tenant_id` BIGINT UNSIGNED NOT NULL,
  `platform_code` VARCHAR(40) NOT NULL COMMENT 'baijiahao/toutiao/zhihu/weixin_mp/...',
  `account_name` VARCHAR(120) NOT NULL,
  `login_name` VARCHAR(120) NOT NULL DEFAULT '',
  -- 注:cookies_cipher 必填,首次未登录可写入空字符串(由应用层保证)。
  -- 这里不能用 DEFAULT '' —— MEDIUMTEXT 在 MySQL 5.7 不支持默认值字面量。
  `cookies_cipher` MEDIUMTEXT NOT NULL,
  `extra_config` JSON NULL,
  `status` VARCHAR(20) NOT NULL DEFAULT 'unknown' COMMENT 'unknown/healthy/expired/banned',
  `last_check_at` TIMESTAMP NULL DEFAULT NULL,
  `last_check_note` VARCHAR(500) NOT NULL DEFAULT '',
  `created_by` BIGINT UNSIGNED NOT NULL DEFAULT 0,
  `created_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  `updated_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
  `deleted_at` TIMESTAMP NULL DEFAULT NULL,
  PRIMARY KEY (`id`),
  KEY `idx_tenant_platform` (`tenant_id`, `platform_code`, `status`, `deleted_at`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci COMMENT='平台账号(cookies 加密)';

CREATE TABLE `publish_records` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `tenant_id` BIGINT UNSIGNED NOT NULL,
  `article_id` BIGINT UNSIGNED NOT NULL,
  `platform_code` VARCHAR(40) NOT NULL,
  `account_id` BIGINT UNSIGNED NOT NULL DEFAULT 0 COMMENT '0=手动登记',
  `mode` VARCHAR(20) NOT NULL DEFAULT 'manual' COMMENT 'manual/auto',
  `published_url` VARCHAR(500) NOT NULL DEFAULT '',
  `platform_post_id` VARCHAR(120) NOT NULL DEFAULT '',
  `status` VARCHAR(20) NOT NULL DEFAULT 'pending' COMMENT 'pending/running/success/failed',
  `error_code` VARCHAR(60) NOT NULL DEFAULT '',
  `error_message` VARCHAR(500) NOT NULL DEFAULT '',
  `published_at` TIMESTAMP NULL DEFAULT NULL,
  `extra` JSON NULL,
  `created_by` BIGINT UNSIGNED NOT NULL DEFAULT 0,
  `created_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  `updated_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
  PRIMARY KEY (`id`),
  KEY `idx_tenant_status` (`tenant_id`, `status`, `created_at`),
  KEY `idx_article` (`article_id`, `platform_code`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci COMMENT='发布记录';
