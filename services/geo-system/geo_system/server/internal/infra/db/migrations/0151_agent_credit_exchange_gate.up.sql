-- ============================================================================
-- 0151 · 代理级「名下客户余额兑换算力入口」总闸(与充值总闸 agent_recharge_enabled 对称,迁移 0148)。
--
-- 背景:余额兑换算力入口默认对所有客户开启。部分代理只走「自己手动给客户充值/兑换算力」、
-- 不希望名下客户在门户自助把余额兑成算力。此前兑换只有逐客户开关(credit_exchange_enabled,迁移 0131),
-- 缺一个「代理统一管控其名下全部客户」的总闸(与充值 agent_recharge_enabled 语义/控制点一一对应)。
--
-- 需求是【代理统一管控其名下全部客户】(不是逐个客户开/关):
--   agent_credit_exchange_enabled=1(默认) → 该代理名下所有企业客户都可自助兑换算力;
--   agent_credit_exchange_enabled=0        → 该代理名下所有企业客户一律隐藏门户兑换 UI,只能由代理手动处理。
-- 门禁在兑换时动态判定(中心 credit.BuyCredits/BuyCreditsBySpend、node pricing.BuyCreditsNode 解析客户
-- 归属代理后查此闸),无需在建客户时逐个写值;对已有客户与新客户同时即时生效。仅 org_type='agent' 行有意义。
--
-- 默认 1(开启):向后兼容,现网代理名下客户兑换行为不变;代理按需统一关闭。
-- 节点形态(节点代理)走对等的节点级总闸:系统设置 node_credit_exchange_off(节点本地无 agent 行,改用节点级配置承载)。
-- ============================================================================
ALTER TABLE organizations
  ADD COLUMN agent_credit_exchange_enabled TINYINT(1) NOT NULL DEFAULT 1
    COMMENT '代理级总闸:名下客户余额兑换算力入口;1=名下客户均可自助兑换(默认) 0=统一关闭(隐藏门户兑换UI);仅 org_type=agent 有意义'
    AFTER agent_recharge_enabled;
