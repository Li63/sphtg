-- 0060 down:回退到旧供应商(超级媒介)结构。best-effort,缓存类数据丢失可接受。

DROP TABLE IF EXISTS `chaojimeijie_rewrite_messages`;

TRUNCATE TABLE `chaojimeijie_sync_log`;
ALTER TABLE `chaojimeijie_sync_log`
  CHANGE COLUMN `model_id` `kind` VARCHAR(20) NOT NULL DEFAULT '' COMMENT '同步类别 news/wemedia/all';

DROP TABLE IF EXISTS `chaojimeijie_resources`;
CREATE TABLE `chaojimeijie_resources` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `kind` VARCHAR(20) NOT NULL,
  `resource_id` BIGINT NOT NULL,
  `name` VARCHAR(200) NOT NULL DEFAULT '',
  `price` DECIMAL(10,2) NOT NULL DEFAULT 0,
  `video_price` DECIMAL(10,2) NOT NULL DEFAULT 0,
  `trend_price` DECIMAL(10,2) NOT NULL DEFAULT 0,
  `area` INT NOT NULL DEFAULT 0,
  `channel_type` INT NOT NULL DEFAULT 0,
  `platform` INT NOT NULL DEFAULT 0,
  `industry_category` INT NOT NULL DEFAULT 0,
  `news_source` INT NOT NULL DEFAULT 0,
  `entrance_level` INT NOT NULL DEFAULT 0,
  `publish_speed` INT NOT NULL DEFAULT 0,
  `link_type` INT NOT NULL DEFAULT 0,
  `special_industry` INT NOT NULL DEFAULT 0,
  `fans_number` INT NOT NULL DEFAULT 0,
  `read_number` INT NOT NULL DEFAULT 0,
  `like_number` INT NOT NULL DEFAULT 0,
  `publish_daily` INT NOT NULL DEFAULT 0,
  `published_avg` INT NOT NULL DEFAULT 0,
  `published_rate` INT NOT NULL DEFAULT 0,
  `is_authenticated` TINYINT(1) NOT NULL DEFAULT 0,
  `is_official` TINYINT(1) NOT NULL DEFAULT 0,
  `can_video` TINYINT(1) NOT NULL DEFAULT 0,
  `can_trend` TINYINT(1) NOT NULL DEFAULT 0,
  `can_weekend` TINYINT(1) NOT NULL DEFAULT 0,
  `entrance_link` VARCHAR(500) NOT NULL DEFAULT '',
  `case_link` VARCHAR(500) NOT NULL DEFAULT '',
  `homepage_focus_image_url` VARCHAR(500) NOT NULL DEFAULT '',
  `homepage_recommend_time` VARCHAR(100) NOT NULL DEFAULT '',
  `remark` VARCHAR(500) NOT NULL DEFAULT '',
  `status` INT NOT NULL DEFAULT 1,
  `raw` JSON NULL,
  `fetched_at` DATETIME NULL,
  `created_at` DATETIME NULL,
  `updated_at` DATETIME NULL,
  PRIMARY KEY (`id`),
  UNIQUE KEY `uk_kind_resource` (`kind`, `resource_id`),
  KEY `idx_kind_status` (`kind`, `status`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COMMENT='媒体广场资源缓存';

DELETE FROM `chaojimeijie_credentials`;
ALTER TABLE `chaojimeijie_credentials`
  CHANGE COLUMN `app_key_cipher` `secret_cipher` MEDIUMTEXT NOT NULL COMMENT 'AES-256-GCM 加密后的 secret 密文',
  ADD COLUMN `appid` VARCHAR(120) NOT NULL DEFAULT '' COMMENT '外部代理 appid' AFTER `id`,
  ADD COLUMN `notify_url` VARCHAR(500) NOT NULL DEFAULT '' COMMENT '事件回调 URL' AFTER `secret_cipher`;
