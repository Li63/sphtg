-- 0062 down:回滚域改名(先回滚 platform_code 存量数据,再回滚表名)。
UPDATE `publish_records` SET `platform_code` = 'chaojimeijie' WHERE `platform_code` = 'meiti';

RENAME TABLE
  `meiti_credentials`      TO `chaojimeijie_credentials`,
  `meiti_resources`        TO `chaojimeijie_resources`,
  `meiti_sync_log`         TO `chaojimeijie_sync_log`,
  `meiti_rewrite_messages` TO `chaojimeijie_rewrite_messages`;
