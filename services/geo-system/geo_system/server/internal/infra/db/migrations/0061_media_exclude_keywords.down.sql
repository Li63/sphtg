-- 0061 down:移除同步排除关键词列。
ALTER TABLE `chaojimeijie_credentials`
  DROP COLUMN `exclude_keywords`;
