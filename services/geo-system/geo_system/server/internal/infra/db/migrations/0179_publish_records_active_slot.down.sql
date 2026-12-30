ALTER TABLE `publish_records`
  DROP KEY `uk_pub_active_slot`,
  DROP COLUMN `active_slot`;
-- 存量收敛(duplicate_migrated)不可逆,down 仅移除结构。
