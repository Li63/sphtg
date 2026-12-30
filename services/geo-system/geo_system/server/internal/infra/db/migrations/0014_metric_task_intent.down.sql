-- 0014 rollback。
ALTER TABLE `proxy_assignments` DROP INDEX `uk_platform_account`;

ALTER TABLE `metric_tasks`
  DROP COLUMN `source_url`,
  DROP COLUMN `region`,
  DROP COLUMN `brand_description`,
  DROP COLUMN `product_description`,
  DROP COLUMN `brand_aliases`,
  DROP COLUMN `brand_name`;
