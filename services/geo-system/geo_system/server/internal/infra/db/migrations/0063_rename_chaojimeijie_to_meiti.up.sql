-- 0062 媒体广场域全量改名:chaojimeijie → meiti(表名 + publish_records.platform_code 存量数据)。
--
-- 代码侧已把包名 / PlatformCode 值 / 各 TableName 全部改为 meiti;此迁移让数据库与之对齐:
--   1. 凭证 / 资源缓存 / 同步日志 / 改稿留言 4 张表重命名为 meiti_*;
--   2. publish_records 历史投放订单的 platform_code 由 chaojimeijie 改为 meiti。
-- 注:这些表的索引/主键名未带表名前缀,RENAME TABLE 会自动保留,无需重建。

RENAME TABLE
  `chaojimeijie_credentials`      TO `meiti_credentials`,
  `chaojimeijie_resources`        TO `meiti_resources`,
  `chaojimeijie_sync_log`         TO `meiti_sync_log`,
  `chaojimeijie_rewrite_messages` TO `meiti_rewrite_messages`;

UPDATE `publish_records` SET `platform_code` = 'meiti' WHERE `platform_code` = 'chaojimeijie';
