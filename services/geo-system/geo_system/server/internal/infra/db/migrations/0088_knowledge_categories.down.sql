-- 回滚 0088:先去掉 knowledge_items 的分类字段与索引,再删分类表。
ALTER TABLE `knowledge_items`
  DROP KEY `idx_tenant_category`,
  DROP COLUMN `category_id`;

DROP TABLE IF EXISTS `knowledge_categories`;
