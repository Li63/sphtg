-- ============================================================================
-- 0088 · 知识库分类(企业自定义)
--
-- 每个企业自行维护一份知识库分类清单(knowledge_categories),供:
--   1) 知识库按分类归档 / 筛选(KnowledgeListView 左侧导航)
--   2) 文章 / 自动化 / 测评生成时「从某分类手动选知识库」
--
-- 约定(与 article_categories / image_categories 完全对齐):
--   - knowledge_items.category_id = 0 视为「默认分类」—— 虚拟桶,不在本表里建行。
--     存量知识条目天然归属默认分类;默认分类不可删除 / 不可改名(它不是一行记录)。
--   - 用户新建的分类是 id>0 的真实记录,可增删改查。
--   - 删除某用户分类时,其下知识条目的 category_id 被重置为 0(回到默认分类),不丢知识。
-- ============================================================================

CREATE TABLE `knowledge_categories` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `tenant_id` BIGINT UNSIGNED NOT NULL,
  `name` VARCHAR(60) NOT NULL,
  `description` VARCHAR(200) NOT NULL DEFAULT '',
  `sort_order` INT NOT NULL DEFAULT 0,
  `created_by` BIGINT UNSIGNED NOT NULL DEFAULT 0,
  `created_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  `updated_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
  `deleted_at` TIMESTAMP NULL DEFAULT NULL,
  PRIMARY KEY (`id`),
  UNIQUE KEY `uk_tenant_name_alive` (`tenant_id`, `name`, `deleted_at`),
  KEY `idx_tenant_sort` (`tenant_id`, `sort_order`, `deleted_at`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci COMMENT='知识库分类(企业自定义)';

ALTER TABLE `knowledge_items`
  ADD COLUMN `category_id` BIGINT UNSIGNED NOT NULL DEFAULT 0
    COMMENT '关联 knowledge_categories.id;0=默认分类' AFTER `source`,
  ADD KEY `idx_tenant_category` (`tenant_id`, `category_id`, `deleted_at`);
