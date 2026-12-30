-- 0051_agent_hierarchy.up.sql
-- P3 代理体系:给 organizations 增加"组织类型"与"所属代理"。
--   org_type        : enterprise(企业客户,默认)| agent(代理/经销商)
--   parent_agent_id : 0 = 超管直客;>0 = 该企业客户所属的代理租户 ID
-- 代理本身是 org_type='agent' 的租户;其名下企业客户的 parent_agent_id = 代理租户 ID。
ALTER TABLE `organizations`
  ADD COLUMN `org_type` VARCHAR(20) NOT NULL DEFAULT 'enterprise' COMMENT 'enterprise|agent' AFTER `display_name`,
  ADD COLUMN `parent_agent_id` BIGINT UNSIGNED NOT NULL DEFAULT 0 COMMENT '0=超管直客;>0=所属代理租户ID' AFTER `org_type`,
  ADD KEY `idx_org_type` (`org_type`),
  ADD KEY `idx_parent_agent` (`parent_agent_id`);
