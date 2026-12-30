-- ============================================================================
-- 0010 · 文章分类(用户自定义)
--
-- 每个企业自行维护一份分类清单(article_categories),供:
--   1) AI 生成文章时选分类(可空)
--   2) 文章集合 filter 按分类筛
--   3) 文章列表页按分类筛
--
-- articles.category_id 关联到这张表;旧的 articles.category(VARCHAR)字段保留兼容,
-- 不再写入,Phase 后续 migration 再清理。
-- ============================================================================

CREATE TABLE `article_categories` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `tenant_id` BIGINT UNSIGNED NOT NULL,
  `name` VARCHAR(60) NOT NULL,
  `description` VARCHAR(200) NOT NULL DEFAULT '',
  `sort_order` INT NOT NULL DEFAULT 0,
  `article_count` INT NOT NULL DEFAULT 0 COMMENT '冗余计数,定时刷新或文章状态变化时维护',
  `created_by` BIGINT UNSIGNED NOT NULL DEFAULT 0,
  `created_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  `updated_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
  `deleted_at` TIMESTAMP NULL DEFAULT NULL,
  PRIMARY KEY (`id`),
  UNIQUE KEY `uk_tenant_name_alive` (`tenant_id`, `name`, `deleted_at`),
  KEY `idx_tenant_sort` (`tenant_id`, `sort_order`, `deleted_at`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci COMMENT='文章分类(企业自定义)';

ALTER TABLE `articles`
  ADD COLUMN `category_id` BIGINT UNSIGNED NOT NULL DEFAULT 0
    COMMENT '关联 article_categories.id;0=未分类' AFTER `slug`,
  ADD KEY `idx_tenant_category` (`tenant_id`, `category_id`);
