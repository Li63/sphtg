-- 回滚 0121:移除 automation_templates.include_brand_in_title 列。
ALTER TABLE `automation_templates` DROP COLUMN `include_brand_in_title`;
