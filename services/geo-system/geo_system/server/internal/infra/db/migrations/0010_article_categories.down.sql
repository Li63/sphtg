ALTER TABLE `articles`
  DROP INDEX `idx_tenant_category`,
  DROP COLUMN `category_id`;

DROP TABLE IF EXISTS `article_categories`;
