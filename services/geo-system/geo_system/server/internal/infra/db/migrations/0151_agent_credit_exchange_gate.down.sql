-- 回滚 0151:移除代理级「名下客户余额兑换算力入口」总闸列。
ALTER TABLE organizations DROP COLUMN agent_credit_exchange_enabled;
