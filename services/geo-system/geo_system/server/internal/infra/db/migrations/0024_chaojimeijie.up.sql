-- 0024 媒体广场对接(外部新闻媒体 / 自媒体投放渠道)。
--
-- 业务背景:
--   企业生成的文章可投放到外部新闻媒体 / 自媒体资源。
--   下单流程必须经过超管审核,以避免外部账单失控。
--   "超级媒介"为内部代码,任何用户可见文案均称作"媒体广场"。
--
-- 表清单:
--   1. chaojimeijie_credentials 平台凭证(appid / secret 密文 / notify_url),单行
--   2. chaojimeijie_resources   外部媒体资源缓存,按 kind+resource_id 唯一
--   3. chaojimeijie_sync_log    手动同步记录(用于 10 分钟限频)
--   4. publish_records          通过 extra JSON 字段存订单关联,无 schema 变更
--   5. automation_templates     通过 extra JSON 字段存渠道配置,无 schema 变更

CREATE TABLE `chaojimeijie_credentials` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `appid` VARCHAR(120) NOT NULL DEFAULT '' COMMENT '外部代理 appid',
  `secret_cipher` MEDIUMTEXT NOT NULL COMMENT 'AES-256-GCM 加密后的 secret 密文',
  `notify_url` VARCHAR(500) NOT NULL DEFAULT '' COMMENT '事件回调 URL,外部平台 POST 通知到这里',
  `base_url` VARCHAR(200) NOT NULL DEFAULT '' COMMENT '接口基础地址,留空使用默认 https://vip.chaojimeijie.com/api',
  `created_at` DATETIME NULL,
  `updated_at` DATETIME NULL,
  PRIMARY KEY (`id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COMMENT='媒体广场对接凭证';

CREATE TABLE `chaojimeijie_resources` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `kind` VARCHAR(20) NOT NULL COMMENT '资源类别 news=新闻媒体 wemedia=自媒体',
  `resource_id` BIGINT NOT NULL COMMENT '外部资源 id',
  `name` VARCHAR(200) NOT NULL DEFAULT '' COMMENT '媒体名称',
  `price` DECIMAL(10,2) NOT NULL DEFAULT 0 COMMENT '主价格(新闻媒体/自媒体图文价格)',
  `video_price` DECIMAL(10,2) NOT NULL DEFAULT 0 COMMENT '自媒体视频价格',
  `trend_price` DECIMAL(10,2) NOT NULL DEFAULT 0 COMMENT '自媒体动态价格',
  `area` INT NOT NULL DEFAULT 0 COMMENT '所属地区编号',
  `channel_type` INT NOT NULL DEFAULT 0 COMMENT '频道类型(新闻媒体)',
  `platform` INT NOT NULL DEFAULT 0 COMMENT '所属平台(自媒体)',
  `industry_category` INT NOT NULL DEFAULT 0 COMMENT '行业分类(自媒体)',
  `news_source` INT NOT NULL DEFAULT 0 COMMENT '新闻源(新闻媒体)',
  `entrance_level` INT NOT NULL DEFAULT 0 COMMENT '入口级别(新闻媒体)',
  `publish_speed` INT NOT NULL DEFAULT 0 COMMENT '发稿速度(新闻媒体)',
  `link_type` INT NOT NULL DEFAULT 0 COMMENT '链接类型(新闻媒体)',
  `special_industry` INT NOT NULL DEFAULT 0 COMMENT '特殊行业(新闻媒体)',
  `fans_number` INT NOT NULL DEFAULT 0 COMMENT '参考粉丝数枚举(自媒体)',
  `read_number` INT NOT NULL DEFAULT 0 COMMENT '参考阅读数枚举(自媒体)',
  `like_number` INT NOT NULL DEFAULT 0 COMMENT '参考点赞数枚举(自媒体)',
  `publish_daily` INT NOT NULL DEFAULT 0 COMMENT '每日可发篇数(自媒体)',
  `published_avg` INT NOT NULL DEFAULT 0 COMMENT '平均发稿时间(分钟)',
  `published_rate` INT NOT NULL DEFAULT 0 COMMENT '发稿率 0~100',
  `is_authenticated` TINYINT(1) NOT NULL DEFAULT 0 COMMENT '是否已认证(自媒体)',
  `is_official` TINYINT(1) NOT NULL DEFAULT 0 COMMENT '是否官方(自媒体)',
  `can_video` TINYINT(1) NOT NULL DEFAULT 0 COMMENT '是否支持视频(自媒体)',
  `can_trend` TINYINT(1) NOT NULL DEFAULT 0 COMMENT '是否支持动态(自媒体)',
  `can_weekend` TINYINT(1) NOT NULL DEFAULT 0 COMMENT '周末是否可发(自媒体)',
  `entrance_link` VARCHAR(500) NOT NULL DEFAULT '' COMMENT '入口链接',
  `case_link` VARCHAR(500) NOT NULL DEFAULT '' COMMENT '案例链接',
  `homepage_focus_image_url` VARCHAR(500) NOT NULL DEFAULT '' COMMENT '首页焦点图(新闻媒体)',
  `homepage_recommend_time` VARCHAR(100) NOT NULL DEFAULT '' COMMENT '首页推荐时长(新闻媒体)',
  `remark` VARCHAR(500) NOT NULL DEFAULT '' COMMENT '备注',
  `status` INT NOT NULL DEFAULT 1 COMMENT '资源状态枚举(外部)',
  `raw` JSON NULL COMMENT '原始 JSON(防止后续新增字段时需要再迁移)',
  `fetched_at` DATETIME NULL COMMENT '最近一次外部拉到本条的时间',
  `created_at` DATETIME NULL,
  `updated_at` DATETIME NULL,
  PRIMARY KEY (`id`),
  UNIQUE KEY `uk_kind_resource` (`kind`, `resource_id`),
  KEY `idx_kind_area` (`kind`, `area`),
  KEY `idx_kind_channel` (`kind`, `channel_type`),
  KEY `idx_kind_platform` (`kind`, `platform`),
  KEY `idx_kind_price` (`kind`, `price`),
  KEY `idx_kind_status` (`kind`, `status`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COMMENT='媒体广场资源缓存';

CREATE TABLE `chaojimeijie_sync_log` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `tenant_id` BIGINT NOT NULL DEFAULT 0 COMMENT '触发同步的租户 id;0 表示系统/超管全量',
  `kind` VARCHAR(20) NOT NULL DEFAULT '' COMMENT '同步类别 news/wemedia/all',
  `trigger_type` VARCHAR(20) NOT NULL DEFAULT '' COMMENT '触发方式 manual/auto/notify',
  `result` VARCHAR(20) NOT NULL DEFAULT '' COMMENT '成功/失败 success/failed',
  `affected` INT NOT NULL DEFAULT 0 COMMENT '本次同步影响的资源数',
  `error_message` VARCHAR(500) NOT NULL DEFAULT '',
  `started_at` DATETIME NULL,
  `finished_at` DATETIME NULL,
  PRIMARY KEY (`id`),
  KEY `idx_tenant_started` (`tenant_id`, `started_at`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COMMENT='媒体广场资源同步记录(限频用)';
