-- 回滚 0006:按反向依赖删表 + 还原 ALTER。
DROP TABLE IF EXISTS `leads`;
DROP TABLE IF EXISTS `site_publish_logs`;
DROP TABLE IF EXISTS `article_collections`;
DROP TABLE IF EXISTS `pages`;
DROP TABLE IF EXISTS `sites`;
DROP TABLE IF EXISTS `themes`;

ALTER TABLE `articles`
  DROP INDEX `uk_tenant_slug_alive`,
  DROP COLUMN `slug`;

ALTER TABLE `organizations`
  DROP COLUMN `business_hours`,
  DROP COLUMN `slogan`,
  DROP COLUMN `wechat`,
  DROP COLUMN `address`;
