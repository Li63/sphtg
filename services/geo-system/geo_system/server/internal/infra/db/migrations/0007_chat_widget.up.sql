-- ============================================================================
-- 0007 · AI 客服 widget 数据模型
--
-- 新增 3 张表 + 给 knowledge_chunks 加 visibility 字段。
--   1) chat_settings   每个 site 一份 AI 客服配置
--   2) chat_sessions   一次访问对话
--   3) chat_messages   单条消息
--
-- 安全设计:
--   knowledge_chunks.visibility 默认 'internal_only',AI 客服只检索 'site_public'。
--   企业要明确在 portal 里勾选才允许暴露给客服 - 零意外泄露。
-- ============================================================================

ALTER TABLE `knowledge_chunks`
  ADD COLUMN `visibility` VARCHAR(20) NOT NULL DEFAULT 'internal_only'
    COMMENT 'internal_only / site_public' AFTER `content`,
  ADD KEY `idx_tenant_visibility` (`tenant_id`, `visibility`);

CREATE TABLE `chat_settings` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `site_id` BIGINT UNSIGNED NOT NULL,
  `tenant_id` BIGINT UNSIGNED NOT NULL,
  `enabled` TINYINT(1) NOT NULL DEFAULT 0 COMMENT '默认关,企业明确启用才出现',
  `agent_name` VARCHAR(60) NOT NULL DEFAULT '小元',
  `agent_avatar_url` VARCHAR(500) NOT NULL DEFAULT '',
  `welcome_message` VARCHAR(500) NOT NULL DEFAULT '您好,我是 AI 助手,有什么可以帮您?',
  `system_prompt_extra` TEXT,
  `conversion_goal_id` BIGINT UNSIGNED NOT NULL DEFAULT 0,
  `working_hours` JSON NULL COMMENT '工作时间;非工作时间显示留言',
  `monthly_message_limit` INT NOT NULL DEFAULT 5000,
  `monthly_used` INT NOT NULL DEFAULT 0,
  `monthly_reset_at` TIMESTAMP NULL DEFAULT NULL,
  `rag_top_k` INT NOT NULL DEFAULT 5,
  `trigger_pages` JSON NULL COMMENT '出现页面白名单;空=全站',
  `created_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  `updated_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
  PRIMARY KEY (`id`),
  UNIQUE KEY `uk_site` (`site_id`),
  KEY `idx_tenant` (`tenant_id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci COMMENT='AI 客服站点配置';

CREATE TABLE `chat_sessions` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `tenant_id` BIGINT UNSIGNED NOT NULL,
  `site_id` BIGINT UNSIGNED NOT NULL,
  `visitor_id` CHAR(36) NOT NULL DEFAULT '',
  `visitor_ip` VARCHAR(45) NOT NULL DEFAULT '',
  `user_agent` VARCHAR(500) NOT NULL DEFAULT '',
  `locale` VARCHAR(20) NOT NULL DEFAULT '',
  `referer` VARCHAR(500) NOT NULL DEFAULT '',
  `started_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  `last_message_at` TIMESTAMP NULL DEFAULT NULL,
  `message_count` INT NOT NULL DEFAULT 0,
  `lead_id` BIGINT UNSIGNED NOT NULL DEFAULT 0 COMMENT '若访客留资,关联 leads.id',
  `resolved` VARCHAR(20) NOT NULL DEFAULT '' COMMENT 'good/bad/'''';AI 自评 + 用户评价',
  `created_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  PRIMARY KEY (`id`),
  KEY `idx_tenant_time` (`tenant_id`, `created_at`),
  KEY `idx_site_time` (`site_id`, `created_at`),
  KEY `idx_visitor` (`visitor_id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci COMMENT='AI 客服会话';

CREATE TABLE `chat_messages` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `session_id` BIGINT UNSIGNED NOT NULL,
  `role` VARCHAR(20) NOT NULL COMMENT 'user / assistant / system',
  `content` MEDIUMTEXT NOT NULL,
  `citations` JSON NULL COMMENT '[{chunk_id, item_title, snippet}]',
  `tokens` INT NOT NULL DEFAULT 0,
  `latency_ms` INT NOT NULL DEFAULT 0,
  `feedback` VARCHAR(10) NOT NULL DEFAULT '' COMMENT 'up / down / '''';用户对此条点赞踩',
  `created_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  PRIMARY KEY (`id`),
  KEY `idx_session_time` (`session_id`, `created_at`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci COMMENT='AI 客服消息';
