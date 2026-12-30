-- 回滚 0066:移除 node_licenses.node_base_url 列。
ALTER TABLE `node_licenses` DROP COLUMN `node_base_url`;
