-- ============================================================================
-- 0124 · 企业 AI 官网对接微信公众号(R12)。
--
-- 形态:每个客户(代理)对接自己的微信公众号;平台(总后台)也可配一个。企业 AI 官网访客扫描
-- 「带参二维码」关注其归属代理/平台的公众号 → 关注事件落库绑定 → 后续可经公众号推送客资提醒、
-- 更新与运营技巧(商学院,复用 announcement 域内容)。
--
-- ⚠ 与「微信支付」不同主体:支付只存 app_id;公众号需 app_secret/token(+ 可选 EncodingAESKey),
-- 故单独建表,密钥经中心 master_key AES 加密落库(app_secret_cipher / encoding_aes_key_cipher)。
--
-- wechat_official_accounts:公众号配置(平台一行 owner_type=platform;每代理一行 owner_type=agent)。
-- wechat_followers:关注者(openid)与所属企业的绑定 + 关注状态。
-- ============================================================================
CREATE TABLE IF NOT EXISTS `wechat_official_accounts` (
  `id`                     BIGINT NOT NULL AUTO_INCREMENT,
  `owner_type`             VARCHAR(10) NOT NULL DEFAULT 'agent' COMMENT 'platform=平台总后台 / agent=代理',
  `agent_tenant_id`        BIGINT NOT NULL DEFAULT 0 COMMENT '代理租户 id;owner_type=platform 时为 0',
  `app_id`                 VARCHAR(64) NOT NULL DEFAULT '',
  `app_secret_cipher`      VARCHAR(512) NOT NULL DEFAULT '' COMMENT 'AppSecret 密文(master_key 加密)',
  `mp_token`               VARCHAR(64) NOT NULL DEFAULT '' COMMENT '服务器配置 Token(消息校验)',
  `encoding_aes_key_cipher` VARCHAR(512) NOT NULL DEFAULT '' COMMENT 'EncodingAESKey 密文(安全模式,可空=明文模式)',
  `account_type`           VARCHAR(20) NOT NULL DEFAULT 'service' COMMENT 'service=认证服务号(可带参码/模板消息) / subscription=订阅号',
  `name`                   VARCHAR(120) NOT NULL DEFAULT '' COMMENT '公众号显示名',
  `qr_image_url`           VARCHAR(500) NOT NULL DEFAULT '' COMMENT '静态二维码图(无认证服务号时回落用)',
  `enabled`                TINYINT(1) NOT NULL DEFAULT 0,
  `created_at`             DATETIME NOT NULL,
  `updated_at`             DATETIME NOT NULL,
  PRIMARY KEY (`id`),
  UNIQUE KEY `uniq_owner` (`owner_type`, `agent_tenant_id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COMMENT='微信公众号配置(平台/代理各自对接)';

CREATE TABLE IF NOT EXISTS `wechat_followers` (
  `id`              BIGINT NOT NULL AUTO_INCREMENT,
  `mp_account_id`   BIGINT NOT NULL COMMENT 'wechat_official_accounts.id',
  `open_id`         VARCHAR(64) NOT NULL,
  `union_id`        VARCHAR(64) NOT NULL DEFAULT '',
  `scene_value`     VARCHAR(64) NOT NULL DEFAULT '' COMMENT '带参二维码 scene(承载来源企业 id 等)',
  `bound_tenant_id` BIGINT NOT NULL DEFAULT 0 COMMENT '扫码来源的企业租户 id(归因)',
  `subscribed`      TINYINT(1) NOT NULL DEFAULT 1,
  `nickname`        VARCHAR(120) NOT NULL DEFAULT '',
  `subscribed_at`   DATETIME NULL,
  `unsubscribed_at` DATETIME NULL,
  `created_at`      DATETIME NOT NULL,
  `updated_at`      DATETIME NOT NULL,
  PRIMARY KEY (`id`),
  UNIQUE KEY `uniq_account_openid` (`mp_account_id`, `open_id`),
  KEY `idx_bound_tenant` (`bound_tenant_id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COMMENT='微信公众号关注者绑定';
