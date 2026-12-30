-- 0011_drop_mock_platform.down.sql
--
-- 删除是单向操作,这里不试图重建被删的 mock 规则/账号/记录。
-- 留空意味着 rollback 时只是把 schema_migrations 标志位回退,
-- 不会重新插入 mock 数据(本来也没有必要)。

SELECT 1;
