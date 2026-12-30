-- 0053_payment_method_routes.up.sql
-- 支付方式 → 支付通道 路由。
--
-- 解耦"支付方式"(用户看到/选择:微信/支付宝/银联)与"支付通道"(后端处理的网关:
-- 微信原生/支付宝原生/银联原生/易支付聚合)。超管可选择每个支付方式走哪个已启用通道:
-- 例如「微信支付」既可走微信原生通道,也可走易支付聚合通道。
-- 某方式可用 = 该方式 enabled 且其路由到的通道已启用并配置好。

CREATE TABLE `payment_method_routes` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `method` VARCHAR(20) NOT NULL COMMENT '支付方式:wechat|alipay|unionpay',
  `enabled` TINYINT(1) NOT NULL DEFAULT 0,
  `channel` VARCHAR(20) NOT NULL DEFAULT '' COMMENT '处理该方式的通道 code(yipay/wechat/alipay/unionpay)',
  `created_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  `updated_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
  PRIMARY KEY (`id`),
  UNIQUE KEY `uk_method` (`method`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci COMMENT='支付方式→通道路由';

-- 默认:三种方式各自走同名原生通道,且禁用(待超管选择通道并开启)。
INSERT INTO `payment_method_routes` (`method`, `enabled`, `channel`) VALUES
  ('wechat', 0, 'wechat'),
  ('alipay', 0, 'alipay'),
  ('unionpay', 0, 'unionpay');

-- 充值订单记录用户实际选择的支付方式(channel 记解析后的处理通道)。
ALTER TABLE `recharge_orders`
  ADD COLUMN `method` VARCHAR(20) NOT NULL DEFAULT '' COMMENT '用户选择的支付方式' AFTER `channel`;
