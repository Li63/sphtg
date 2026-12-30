-- 0060 媒体广场对接供应商切换:超级媒介 → 媒体采购网。
--
-- 协议、字段、媒体类型全面变更:
--   - 凭证:appid/secret/notify_url → app_key(密文) + base_url(测试/正式切换)
--   - 资源:int 编码字段 → 中文字符串标签字段 + 多档价 + AI收录;旧缓存作废重建
--   - 同步日志:kind(字符串) → model_id(int)
--   - 新增"改稿留言会话"表(线上改稿双向沟通)
--
-- 说明:资源/同步日志是纯缓存/审计,直接重建;旧凭证为旧供应商密钥,已作废,需超管在
-- 「媒体广场」设置中重新填写 app_key 与接口地址。publish_records 历史订单不迁移(遗留单)。

-- 1. 凭证表:复用 secret_cipher 列改名为 app_key_cipher;移除 appid/notify_url。
DELETE FROM `chaojimeijie_credentials`;
ALTER TABLE `chaojimeijie_credentials`
  DROP COLUMN `appid`,
  DROP COLUMN `notify_url`,
  CHANGE COLUMN `secret_cipher` `app_key_cipher` MEDIUMTEXT NOT NULL COMMENT 'AES-256-GCM 加密后的 app_key 密文',
  MODIFY COLUMN `base_url` VARCHAR(200) NOT NULL DEFAULT '' COMMENT '接口基础地址(测试/正式),空=未配置';

-- 2. 资源缓存:列集大改,直接重建为统一字符串标签结构。
DROP TABLE IF EXISTS `chaojimeijie_resources`;
CREATE TABLE `chaojimeijie_resources` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `model_id` INT NOT NULL DEFAULT 0 COMMENT '媒体类型 1..12(短视频/代写不接入)',
  `resource_id` BIGINT NOT NULL COMMENT '上游资源 id',
  `name` VARCHAR(200) NOT NULL DEFAULT '' COMMENT '媒体名称',
  `price` DECIMAL(10,2) NOT NULL DEFAULT 0 COMMENT '主成本价 price_assign',
  `price2` DECIMAL(10,2) NOT NULL DEFAULT 0 COMMENT '次价 price_yc_assign(微信普条/微博转发)',
  `price3` DECIMAL(10,2) NOT NULL DEFAULT 0 COMMENT '三价 price_car_assign(微博任务)',
  `area` VARCHAR(60) NOT NULL DEFAULT '' COMMENT '区域',
  `category` VARCHAR(60) NOT NULL DEFAULT '' COMMENT '频道/垂直/常见分类',
  `platform` VARCHAR(60) NOT NULL DEFAULT '' COMMENT '平台/综合门户',
  `industry` VARCHAR(60) NOT NULL DEFAULT '' COMMENT '行业类型/特别行业',
  `weight` INT NOT NULL DEFAULT 0 COMMENT '媒体权重',
  `fans` VARCHAR(60) NOT NULL DEFAULT '' COMMENT '参考粉丝(区间字符串)',
  `speed` VARCHAR(60) NOT NULL DEFAULT '' COMMENT '出稿/发布速度',
  `link_type` VARCHAR(60) NOT NULL DEFAULT '' COMMENT '链接类型',
  `ai_include` VARCHAR(120) NOT NULL DEFAULT '' COMMENT 'AI收录引擎(GEO 能力)',
  `case_link` VARCHAR(500) NOT NULL DEFAULT '' COMMENT '媒体案例链接',
  `logo` VARCHAR(500) NOT NULL DEFAULT '' COMMENT '媒体 LOGO/头像',
  `remark` VARCHAR(1000) NOT NULL DEFAULT '' COMMENT '媒体备注',
  `status` INT NOT NULL DEFAULT 1 COMMENT '1 正常 0 暂停 -1 删除',
  `raw` JSON NULL COMMENT '原始 JSON(类型专属字段从此取)',
  `fetched_at` DATETIME NULL,
  `created_at` DATETIME NULL,
  `updated_at` DATETIME NULL,
  PRIMARY KEY (`id`),
  UNIQUE KEY `uk_model_resource` (`model_id`, `resource_id`),
  KEY `idx_model_area` (`model_id`, `area`),
  KEY `idx_model_category` (`model_id`, `category`),
  KEY `idx_model_price` (`model_id`, `price`),
  KEY `idx_model_status` (`model_id`, `status`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COMMENT='媒体广场资源缓存';

-- 3. 同步日志:kind(字符串) → model_id(int)。审计表先清空再改列。
TRUNCATE TABLE `chaojimeijie_sync_log`;
ALTER TABLE `chaojimeijie_sync_log`
  CHANGE COLUMN `kind` `model_id` INT NOT NULL DEFAULT 0 COMMENT '媒体类型 0=全部';

-- 4. 改稿留言会话表。
CREATE TABLE `chaojimeijie_rewrite_messages` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `record_id` BIGINT NOT NULL COMMENT 'publish_records.id',
  `tenant_id` BIGINT NOT NULL DEFAULT 0,
  `direction` VARCHAR(8) NOT NULL DEFAULT '' COMMENT 'out=企业发起 in=上游回复',
  `kind` VARCHAR(16) NOT NULL DEFAULT '' COMMENT 'message/agree/reject/result',
  `content` TEXT NOT NULL,
  `created_at` DATETIME NULL,
  PRIMARY KEY (`id`),
  KEY `idx_record` (`record_id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COMMENT='媒体广场改稿留言会话';
