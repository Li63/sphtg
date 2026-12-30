-- ============================================================================
-- 0075 · 幂等补齐 articles.keyword_group_id。
--
-- 背景:该列原写在 0074 第 4 段,但 0074 早期版本不含它就已被部分库应用
--   (schema_migrations 记为 74)。golang-migrate 不会重跑已应用版本,事后在
--   0074 内追加加列对这些库无效,导致 articles 缺 keyword_group_id —— 文章生成
--   落库(saveArticle → article.Create)报 Error 1054 (Unknown column)。
--
-- 修复:本列改由独立版本 0075 补齐,并做成幂等 —— 列已存在则跳过,缺列则补上。
--   这样可同时覆盖三类库:
--     a) 已应用「旧版 0074(无此列)」→ 这里补列;
--     b) 已应用「新版 0074(含此列)」→ 这里检测到已存在,跳过;
--     c) 全新安装 → 0074(已不含此列)+ 0075 顺序拿到该列。
--   还兼容运维已手动 ALTER 补列的库(同样检测到存在即跳过)。
--
-- 注:本系统支持 MySQL 5.7,而 `ADD COLUMN IF NOT EXISTS` 需 8.0.29+,故用
--   information_schema 探测 + 动态 SQL(PREPARE/EXECUTE)实现跨版本幂等。
--   依赖 DSN 的 multiStatements=true(本仓所有 DSN 既已强制,见 install 写配置注释)。
-- ============================================================================

SET @col_exists := (
  SELECT COUNT(*) FROM information_schema.COLUMNS
   WHERE TABLE_SCHEMA = DATABASE()
     AND TABLE_NAME   = 'articles'
     AND COLUMN_NAME  = 'keyword_group_id'
);

SET @ddl := IF(@col_exists = 0,
  'ALTER TABLE `articles` ADD COLUMN `keyword_group_id` BIGINT NOT NULL DEFAULT 0 COMMENT ''生成来源关键词矩阵id(0=非矩阵生成/手动);测评只参考对应矩阵的文章标题''',
  'SELECT 1');

PREPARE stmt FROM @ddl;
EXECUTE stmt;
DEALLOCATE PREPARE stmt;
