ALTER TABLE `users` DROP INDEX `uk_email_alive`;
-- 注:被占位填充的 email 不主动还原(无法精确判断哪些是占位,且空字符串没有业务价值)
