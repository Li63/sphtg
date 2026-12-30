-- ============================================================================
-- 0080 down · 回滚唯一性硬化的 schema 变更。
--
-- 仅回滚 schema(删生成列 + UNIQUE + 审计表)。
-- 注意:第 1~3 步对重复数据的去重改写【不会自动还原】——原值留痕在
-- user_uniqueness_audit,如需还原请在 down 前据该表手工 UPDATE 回去,否则审计表
-- 一并删除后将丢失原值。
-- ============================================================================

ALTER TABLE `organizations`
  DROP KEY `uk_orgs_active_name`,
  DROP COLUMN `uniq_name`;

ALTER TABLE `users`
  DROP KEY `uk_users_active_tenant_username`,
  DROP COLUMN `uniq_username`;

ALTER TABLE `users`
  DROP KEY `uk_users_active_email`,
  DROP COLUMN `uniq_email`;

DROP TABLE IF EXISTS `user_uniqueness_audit`;
