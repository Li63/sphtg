-- 0061 媒体广场:同步排除关键词。
--
-- 超管可配置一组关键词,同步时媒体名称命中任一关键词即不入库(并在每次全量同步开始时清理存量),
-- 用于过滤上游的测试/占位资源(如 "测试"、"测测")。英文逗号分隔。
ALTER TABLE `chaojimeijie_credentials`
  ADD COLUMN `exclude_keywords` VARCHAR(500) NOT NULL DEFAULT '测试,测测'
    COMMENT '同步时按媒体名称排除的关键词(英文逗号分隔)' AFTER `base_url`;
