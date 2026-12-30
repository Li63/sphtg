-- 回滚 0075:幂等删列(列存在才删),与 up 对称。
SET @col_exists := (
  SELECT COUNT(*) FROM information_schema.COLUMNS
   WHERE TABLE_SCHEMA = DATABASE()
     AND TABLE_NAME   = 'articles'
     AND COLUMN_NAME  = 'keyword_group_id'
);

SET @ddl := IF(@col_exists = 1,
  'ALTER TABLE `articles` DROP COLUMN `keyword_group_id`',
  'SELECT 1');

PREPARE stmt FROM @ddl;
EXECUTE stmt;
DEALLOCATE PREPARE stmt;
