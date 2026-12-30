-- 0101_node_release_distributable.down.sql
DROP INDEX `idx_ready_distributable` ON `node_releases`;
ALTER TABLE `node_releases` DROP COLUMN `distributable`;
