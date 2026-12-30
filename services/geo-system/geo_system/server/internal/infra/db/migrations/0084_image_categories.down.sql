-- 回滚 0084:先去掉 media_items 的分类字段与索引,再删分类表。
ALTER TABLE `media_items`
  DROP KEY `idx_tenant_category`,
  DROP COLUMN `category_id`;

DROP TABLE IF EXISTS `image_categories`;
