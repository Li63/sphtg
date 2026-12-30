-- 回滚 0131:移除企业「充值下单 / 余额兑换算力」双开关。
ALTER TABLE organizations
  DROP COLUMN credit_exchange_enabled,
  DROP COLUMN recharge_enabled;
