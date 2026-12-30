-- 0164 down:不可逆的数据订正,故为 no-op(解锁时未记录哪些行原为锁定,且防复刻锁已产品级停用)。
-- 如确需重新锁定拉取副本,可手工按来源标记重置(不自动执行,避免波及解锁后被企业改写过正文的副本):
--   UPDATE prompt_templates SET content_locked = 1 WHERE source_system_id > 0;
SELECT 1;
