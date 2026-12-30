-- 0095_recharge_order_expire.up.sql
-- 充值订单加过期时刻。
-- 微信 Native code_url 默认 2 小时失效;下单时下发 time_expire 控制「最后可支付时刻」,并把同一时刻
-- 落库 expire_at,供:
--   1) 前端收银台倒计时(以服务端为准,避免本地时钟漂移把没过期的码判过期 / 反之);
--   2) sweeper 把超 expire_at 仍未支付的订单置 expired(关单权威在后端,前端倒计时仅作 UI 提示)。
-- 注:置过期纯属 UI/对账用途——支付成功以第三方回调/查单为权威,入账逻辑接受 expired→paid,
--     即便置过期后第三方仍来成功通知也照常入账,绝不因本地过期吞掉已付的钱。
ALTER TABLE `recharge_orders`
  ADD COLUMN `expire_at` TIMESTAMP NULL DEFAULT NULL
  COMMENT '订单/二维码过期时刻(下单时下发给通道的 time_expire 同值)' AFTER `pay_url`;
