-- 回滚 0120:移除 node_releases.changelog 列。
ALTER TABLE `node_releases` DROP COLUMN `changelog`;
