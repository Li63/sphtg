ALTER TABLE `articles`
  DROP INDEX `idx_articles_tenant_autotpl`,
  DROP COLUMN `automation_template_id`;
