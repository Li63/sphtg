-- 回滚 0067:移除唯一约束与生成列。
ALTER TABLE `agent_brandings`
  DROP INDEX `uk_subdomain_uniq`,
  DROP COLUMN `subdomain_uniq`;
ALTER TABLE `agent_brandings`
  DROP INDEX `uk_custom_domain_uniq`,
  DROP COLUMN `custom_domain_uniq`;
