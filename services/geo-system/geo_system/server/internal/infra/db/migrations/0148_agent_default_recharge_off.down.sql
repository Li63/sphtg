-- 回滚 0148:移除代理级「名下客户自助充值入口」总闸列。
ALTER TABLE organizations DROP COLUMN agent_recharge_enabled;
