-- ============================================================================
-- 0082 down · 回滚业务表唯一性硬化的 schema 变更(删生成列 + UNIQUE)。
-- 注意:去重改写【不会自动还原】,原值留痕在 user_uniqueness_audit(0080 建,本 down 不删)。
-- ============================================================================

ALTER TABLE `article_categories`
  DROP KEY `uk_article_categories_active_name`,
  DROP COLUMN `uniq_name`;

ALTER TABLE `conversion_goals`
  DROP KEY `uk_conversion_goals_active_name`,
  DROP COLUMN `uniq_name`;

ALTER TABLE `keyword_targets`
  DROP KEY `uk_keyword_targets_active_name`,
  DROP COLUMN `uniq_name`;

ALTER TABLE `metric_rules`
  DROP KEY `uk_metric_rules_active_platform`,
  DROP COLUMN `uniq_platform_code`;

ALTER TABLE `articles`
  DROP KEY `uk_articles_active_tenant_slug`,
  DROP COLUMN `uniq_slug`;

ALTER TABLE `pages`
  DROP KEY `uk_pages_active_site_path`,
  DROP COLUMN `uniq_path`;

ALTER TABLE `sites`
  DROP KEY `uk_sites_active_tenant_slug`,
  DROP COLUMN `uniq_slug`;

ALTER TABLE `sites`
  DROP KEY `uk_sites_active_custom_domain`,
  DROP COLUMN `uniq_custom_domain`;
