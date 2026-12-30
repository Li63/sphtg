-- ============================================================================
-- 0084 · 图库分类(企业自定义)
--
-- 每个企业自行维护一份图库分类清单(image_categories),供:
--   1) 图库按分类归档 / 筛选(GalleryView 左侧导航)
--   2) 生成文章时「从某分类随机选图随机插入」(封面 / 正文插图)
--
-- 约定(与 article_categories 的 category_id=0=未分类 保持一致):
--   - media_items.category_id = 0 视为「默认分类」—— 虚拟桶,不在本表里建行。
--     存量图片天然归属默认分类;默认分类不可删除 / 不可改名(它不是一行记录,无可删对象)。
--   - 用户新建的分类是 id>0 的真实记录,可增删改查。
--   - 删除某用户分类时,其下图片的 category_id 被重置为 0(回到默认分类),不会丢图。
-- ============================================================================

CREATE TABLE `image_categories` (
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
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci COMMENT='图库分类(企业自定义)';

ALTER TABLE `media_items`
  ADD COLUMN `category_id` BIGINT UNSIGNED NOT NULL DEFAULT 0
    COMMENT '关联 image_categories.id;0=默认分类' AFTER `source`,
  ADD KEY `idx_tenant_category` (`tenant_id`, `category_id`, `deleted_at`);
