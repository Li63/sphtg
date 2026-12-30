-- 回滚 0004(注意:回滚是为了开发期回退,生产期不建议触发)

ALTER TABLE `publish_records`
  DROP KEY `idx_review`,
  DROP COLUMN `proxy_id`,
  DROP COLUMN `automation_template_id`,
  DROP COLUMN `reviewed_at`,
  DROP COLUMN `reviewed_by`,
  DROP COLUMN `review_note`,
  DROP COLUMN `review_status`;

ALTER TABLE `platform_accounts`
  DROP COLUMN `publish_kind`,
  DROP COLUMN `is_public_pool`;

DROP TABLE IF EXISTS `platform_publish_rules`;
DROP TABLE IF EXISTS `proxy_assignments`;
DROP TABLE IF EXISTS `proxy_pool`;
DROP TABLE IF EXISTS `automation_templates`;
DROP TABLE IF EXISTS `media_items`;
DROP TABLE IF EXISTS `conversion_goals`;
DROP TABLE IF EXISTS `keyword_targets`;

ALTER TABLE `organizations`
  DROP COLUMN `cert_review_note`,
  DROP COLUMN `cert_reviewer_id`,
  DROP COLUMN `cert_reviewed_at`,
  DROP COLUMN `cert_submitted_at`,
  DROP COLUMN `contact_phone`,
  DROP COLUMN `contact_email`,
  DROP COLUMN `logo_url`;
