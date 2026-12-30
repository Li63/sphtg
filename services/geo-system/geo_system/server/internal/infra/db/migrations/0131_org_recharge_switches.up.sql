-- ============================================================================
-- 0131 · 企业「算力充值」双开关(R5)。
--
-- 拆成两个独立开关(语义不同、控制点不同):
--   recharge_enabled         「充钱下单」开关 —— 关闭后企业不能再发起微信/支付宝等扫码充值
--                             (门禁落在 payment.CreateRecharge 唯一下单入口)。关闭仍不影响:
--                             已有余额自由消费、代理主动给该企业充值(TopupCustomer 走代理权限单独控制)。
--   credit_exchange_enabled  「余额兑换算力」开关 —— 关闭后企业不能把钱包余额兑成算力
--                             (门禁落在 credit.BuyCredits/BuyCreditsBySpend 与 node 形态 pricing.BuyCreditsNode)。
--
-- 两开关都「给到代理端」:超管(admin OrgsView)与两种代理(中心 agent CustomersView / 节点 admin node 模式)
-- 都能逐企业切换;代理端经 customerOwnedBy 防越权。
--
-- 默认 1(开启):向后兼容,现网企业行为不变;由超管/代理按需对高风险客户关闭。
-- ============================================================================
ALTER TABLE organizations
  ADD COLUMN recharge_enabled TINYINT(1) NOT NULL DEFAULT 1
    COMMENT '充值下单开关;1=允许自助充值(默认) 0=禁用;关闭仅拦 payment.CreateRecharge,不影响已有余额消费与代理代充'
    AFTER image_auto_annotate,
  ADD COLUMN credit_exchange_enabled TINYINT(1) NOT NULL DEFAULT 1
    COMMENT '余额兑换算力开关;1=允许(默认) 0=禁用;关闭拦 credit.BuyCredits 与 node pricing.BuyCreditsNode'
    AFTER recharge_enabled;
