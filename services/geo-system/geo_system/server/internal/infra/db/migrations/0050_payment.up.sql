-- 0050_payment.up.sql
-- P2 支付地基:超管配置的收款通道 + 充值订单。
--
-- 设计:
--   - 单一资金池:所有真实充值都进超管配置的通道,回调成功后入对应租户的 wallet 余额。
--     代理(中心租户/独立节点)的客户支付同样回中心通道,故不按 tenant 隔离通道配置。
--   - 通道商户密钥(微信 APIv3 key / 支付宝私钥 / 银联证书等)以 AES-GCM 密文整体存 config_cipher,
--     复用 pkg/crypto(同 api_providers.api_key_cipher 模式),明文绝不落库。
--   - 充值订单 order_no 平台内部唯一;回调按 order_no + status 幂等入账(防重复回调重复加钱)。

CREATE TABLE `payment_channels` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `code` VARCHAR(20) NOT NULL COMMENT 'yipay/wechat/alipay/unionpay',
  `display_name` VARCHAR(60) NOT NULL DEFAULT '',
  `enabled` TINYINT(1) NOT NULL DEFAULT 0,
  `config_cipher` MEDIUMTEXT NULL COMMENT 'AES-GCM 密文:该通道的商户配置 JSON(密钥/证书等)',
  `created_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  `updated_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
  PRIMARY KEY (`id`),
  UNIQUE KEY `uk_code` (`code`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci COMMENT='支付收款通道配置(超管)';

CREATE TABLE `recharge_orders` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `order_no` VARCHAR(40) NOT NULL COMMENT '平台内部订单号(唯一)',
  `tenant_id` BIGINT UNSIGNED NOT NULL,
  `user_id` BIGINT UNSIGNED NOT NULL DEFAULT 0 COMMENT '发起充值的用户',
  `amount_cents` BIGINT NOT NULL COMMENT '充值金额(分)',
  `channel` VARCHAR(20) NOT NULL COMMENT 'yipay/wechat/alipay/unionpay',
  `status` VARCHAR(20) NOT NULL DEFAULT 'pending' COMMENT 'pending/paid/failed/expired',
  `provider_order_no` VARCHAR(100) NOT NULL DEFAULT '' COMMENT '第三方流水号',
  `pay_url` VARCHAR(1000) NOT NULL DEFAULT '' COMMENT '二维码内容 / 跳转 URL',
  `notify_raw` TEXT NULL COMMENT '回调原始报文(排查用)',
  `paid_at` TIMESTAMP NULL DEFAULT NULL,
  `created_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  `updated_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
  PRIMARY KEY (`id`),
  UNIQUE KEY `uk_order_no` (`order_no`),
  KEY `idx_tenant_created` (`tenant_id`, `created_at`),
  KEY `idx_status` (`status`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci COMMENT='充值订单';
