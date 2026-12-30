-- 回滚 0069。
ALTER TABLE `organizations`
  DROP COLUMN `migrated_at`,
  DROP COLUMN `migration_status`;
