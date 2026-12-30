-- ============================================================================
-- 0006 · 企业 AI 官网(站点)+ 留资 数据模型
--
-- 引入 6 张新表 + 给 articles 加 slug + 给 organizations 加 4 个对外联系字段。
--   1) themes              站点主题(系统级 + 租户自定义)
--   2) sites               企业站点(一个 tenant 可多站点)
--   3) pages               站点页面(layout JSON 装区块列表)
--   4) article_collections 文章集合(给 ArticleList 区块绑定)
--   5) site_publish_logs   站点发布历史(支持版本回滚)
--   6) leads               留资记录(ContactForm 区块 / AI 客服 / API 落点)
--
-- 设计要点:
--   - 所有业务表带 tenant_id(0=平台级);多租户隔离
--   - sites.slug 在租户内唯一;custom_domain 全局唯一(允许空)
--   - pages.layout 存 [{type,props,binding}] 数组;type 即区块 code
--   - leads.source 区分留资入口(form/chat/api),方便后续分桶统计
-- ============================================================================

-- ─── 1. organizations 扩展对外信息(站点要展示) ─────────────────────────────
-- 0004 已有 contact_email / contact_phone;这里再加 address / wechat / slogan / business_hours。
ALTER TABLE `organizations`
  ADD COLUMN `address` VARCHAR(255) NOT NULL DEFAULT '' AFTER `contact_phone`,
  ADD COLUMN `wechat` VARCHAR(120) NOT NULL DEFAULT '' AFTER `address`,
  ADD COLUMN `slogan` VARCHAR(200) NOT NULL DEFAULT '' AFTER `wechat`,
  ADD COLUMN `business_hours` VARCHAR(200) NOT NULL DEFAULT '' AFTER `slogan`;

-- ─── 2. articles 加 slug(M5 文章详情页要用) ────────────────────────────────
-- slug 为空时同一 tenant 允许多条(deleted_at 纳入 UK 处理重复);
-- 真正对外可访问要求 slug != '',应用层在创建时按 title 拼音生成。
ALTER TABLE `articles`
  ADD COLUMN `slug` VARCHAR(255) NOT NULL DEFAULT '' AFTER `title`,
  ADD UNIQUE KEY `uk_tenant_slug_alive` (`tenant_id`, `slug`, `deleted_at`);

-- ─── 3. themes ──────────────────────────────────────────────────────────────
CREATE TABLE `themes` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `owner_tenant_id` BIGINT UNSIGNED NOT NULL DEFAULT 0 COMMENT '0=系统级共享',
  `code` VARCHAR(40) NOT NULL DEFAULT '' COMMENT '系统主题稳定标识(saas/manufacturing/...)',
  `name` VARCHAR(80) NOT NULL,
  `industry` VARCHAR(60) NOT NULL DEFAULT '' COMMENT '该主题适合的行业',
  `tokens` JSON NOT NULL COMMENT 'CSS Variables:{primary,bg,text,radius,font_family,...}',
  `preview_url` VARCHAR(500) NOT NULL DEFAULT '',
  `is_system` TINYINT(1) NOT NULL DEFAULT 0,
  `enabled` TINYINT(1) NOT NULL DEFAULT 1,
  `sort_order` INT NOT NULL DEFAULT 0,
  `created_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  `updated_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
  PRIMARY KEY (`id`),
  UNIQUE KEY `uk_code` (`code`),
  KEY `idx_owner_enabled` (`owner_tenant_id`, `enabled`, `sort_order`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci COMMENT='站点主题';

-- ─── 4. sites ──────────────────────────────────────────────────────────────
CREATE TABLE `sites` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `tenant_id` BIGINT UNSIGNED NOT NULL,
  `slug` VARCHAR(60) NOT NULL COMMENT '默认子路径 /s/{slug}/,租户内唯一',
  `name` VARCHAR(120) NOT NULL,
  `template_code` VARCHAR(40) NOT NULL DEFAULT '' COMMENT 'fork 时的初始模板 saas/manufacturing/...',
  `theme_id` BIGINT UNSIGNED NOT NULL DEFAULT 0,
  `custom_domain` VARCHAR(255) NOT NULL DEFAULT '',
  `domain_verified_at` TIMESTAMP NULL DEFAULT NULL,
  `icp_number` VARCHAR(40) NOT NULL DEFAULT '' COMMENT '国内备案号;未填则不允许启用 custom_domain',
  `settings` JSON NULL COMMENT 'favicon_url/seo_defaults/og_image_template/...',
  `status` VARCHAR(20) NOT NULL DEFAULT 'draft' COMMENT 'draft/published/suspended',
  `published_at` TIMESTAMP NULL DEFAULT NULL,
  `published_version` INT NOT NULL DEFAULT 0,
  `created_by` BIGINT UNSIGNED NOT NULL DEFAULT 0,
  `created_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  `updated_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
  `deleted_at` TIMESTAMP NULL DEFAULT NULL,
  PRIMARY KEY (`id`),
  UNIQUE KEY `uk_tenant_slug_alive` (`tenant_id`, `slug`, `deleted_at`),
  UNIQUE KEY `uk_custom_domain_alive` (`custom_domain`, `deleted_at`),
  KEY `idx_tenant_status` (`tenant_id`, `status`, `deleted_at`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci COMMENT='企业 AI 官网站点';

-- ─── 5. pages ──────────────────────────────────────────────────────────────
CREATE TABLE `pages` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `site_id` BIGINT UNSIGNED NOT NULL,
  `path` VARCHAR(200) NOT NULL COMMENT '路径,如 / /about /pricing /contact',
  `name` VARCHAR(80) NOT NULL,
  `template_code` VARCHAR(40) NOT NULL DEFAULT '' COMMENT 'fork 时记录的页面模板',
  `layout` JSON NOT NULL COMMENT '区块列表[{type,props,binding}]',
  `seo_title` VARCHAR(200) NOT NULL DEFAULT '',
  `seo_description` VARCHAR(500) NOT NULL DEFAULT '',
  `og_image_url` VARCHAR(500) NOT NULL DEFAULT '',
  `sort_order` INT NOT NULL DEFAULT 0,
  `status` VARCHAR(20) NOT NULL DEFAULT 'draft' COMMENT 'draft/published',
  `is_home` TINYINT(1) NOT NULL DEFAULT 0 COMMENT '是否首页;每个 site 只允许一条 = 1',
  `created_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  `updated_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
  `deleted_at` TIMESTAMP NULL DEFAULT NULL,
  PRIMARY KEY (`id`),
  UNIQUE KEY `uk_site_path_alive` (`site_id`, `path`, `deleted_at`),
  KEY `idx_site_sort` (`site_id`, `sort_order`),
  KEY `idx_site_status` (`site_id`, `status`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci COMMENT='站点页面';

-- ─── 6. article_collections ────────────────────────────────────────────────
CREATE TABLE `article_collections` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `tenant_id` BIGINT UNSIGNED NOT NULL,
  `site_id` BIGINT UNSIGNED NOT NULL,
  `name` VARCHAR(120) NOT NULL,
  `description` VARCHAR(500) NOT NULL DEFAULT '',
  `filter` JSON NULL COMMENT '{keyword_group_id?,article_type?,tags?,limit?}',
  `manual_ids` JSON NULL COMMENT '手动追加或置顶的 article id 数组',
  `sort` VARCHAR(20) NOT NULL DEFAULT 'newest' COMMENT 'newest/oldest/manual',
  `created_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  `updated_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
  `deleted_at` TIMESTAMP NULL DEFAULT NULL,
  PRIMARY KEY (`id`),
  KEY `idx_site` (`site_id`, `deleted_at`),
  KEY `idx_tenant` (`tenant_id`, `deleted_at`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci COMMENT='文章引用集合(给 ArticleList 区块绑定)';

-- ─── 7. site_publish_logs ──────────────────────────────────────────────────
CREATE TABLE `site_publish_logs` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `site_id` BIGINT UNSIGNED NOT NULL,
  `version` INT NOT NULL DEFAULT 0,
  `snapshot` JSON NOT NULL COMMENT '该次发布时全部 pages.layout 的快照,用于回滚',
  `published_by` BIGINT UNSIGNED NOT NULL DEFAULT 0,
  `note` VARCHAR(500) NOT NULL DEFAULT '',
  `created_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  PRIMARY KEY (`id`),
  KEY `idx_site_ver` (`site_id`, `version`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci COMMENT='站点发布历史 / 回滚';

-- ─── 8. leads ──────────────────────────────────────────────────────────────
CREATE TABLE `leads` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `tenant_id` BIGINT UNSIGNED NOT NULL,
  `site_id` BIGINT UNSIGNED NOT NULL DEFAULT 0,
  `page_path` VARCHAR(200) NOT NULL DEFAULT '',
  `goal_id` BIGINT UNSIGNED NOT NULL DEFAULT 0 COMMENT '关联 conversion_goals.id;可空',
  `source` VARCHAR(40) NOT NULL DEFAULT 'form' COMMENT 'form / chat / api',
  `name` VARCHAR(80) NOT NULL DEFAULT '',
  `phone` VARCHAR(40) NOT NULL DEFAULT '',
  `email` VARCHAR(120) NOT NULL DEFAULT '',
  `message` TEXT NOT NULL,
  `extra` JSON NULL COMMENT '自定义字段',
  `visitor_id` CHAR(36) NOT NULL DEFAULT '',
  `source_ip` VARCHAR(45) NOT NULL DEFAULT '',
  `user_agent` VARCHAR(500) NOT NULL DEFAULT '',
  `referer` VARCHAR(500) NOT NULL DEFAULT '',
  `utm_source` VARCHAR(120) NOT NULL DEFAULT '',
  `utm_medium` VARCHAR(120) NOT NULL DEFAULT '',
  `utm_campaign` VARCHAR(120) NOT NULL DEFAULT '',
  `status` VARCHAR(20) NOT NULL DEFAULT 'new' COMMENT 'new/contacted/closed/invalid',
  `assignee_id` BIGINT UNSIGNED NOT NULL DEFAULT 0,
  `note` TEXT,
  `created_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  `updated_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
  PRIMARY KEY (`id`),
  KEY `idx_tenant_status_time` (`tenant_id`, `status`, `created_at`),
  KEY `idx_site_time` (`site_id`, `created_at`),
  KEY `idx_goal_time` (`goal_id`, `created_at`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci COMMENT='留资记录';
