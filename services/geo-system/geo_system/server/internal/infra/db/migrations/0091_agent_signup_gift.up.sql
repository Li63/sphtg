-- 代理「新客自费赠送算力值」逐代理开关 + 金额。
--
-- 背景:平台原有「新企业赠送算力值」(system_settings.billing.new_org_gift_credits,默认 5000)是平台全局、
-- 免费赠送(无扣减方)。此改造让【代理】可自选:开启后,该代理新建企业客户时从【代理自己的算力值】扣这笔
-- 赠送给客户;关闭(默认)则回落平台全局免费赠送,行为与改造前一致。
-- 互斥由建客户处「二选一」保证(开启则不发平台份):
--   中心代理(agent-web)走 credit 直扣(GrantSignupGiftFromAgent,客户侧 biz_type='signup_gift' 去重);
--   节点代理(node 独立部署)走预扣池 saga(NodeGrantToCustomer,幂等键 node_grant_record.idem_key='signup_gift:<客户id>')。
--   agent_signup_gift_enabled  0=关(默认,回落平台赠送) 1=开(从代理算力扣);仅 org_type='agent' 行有意义
--   agent_signup_gift_credits  代理自费赠送的算力值数量;0=不赠送;仅 org_type='agent' 行有意义
-- 默认 0/0:存量代理保持「回落平台赠送」,无需数据回填。
ALTER TABLE `organizations`
  ADD COLUMN `agent_signup_gift_enabled` TINYINT NOT NULL DEFAULT 0
    COMMENT '代理新客自费赠送开关;0=关(默认,回落平台赠送) 1=开(从代理算力扣);仅 org_type=agent 有意义' AFTER `dashboard_fabrication_allowed`,
  ADD COLUMN `agent_signup_gift_credits` BIGINT NOT NULL DEFAULT 0
    COMMENT '代理新客自费赠送的算力值数量(从代理算力扣);0=不赠送;仅 org_type=agent 有意义' AFTER `agent_signup_gift_enabled`;
