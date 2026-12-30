-- 0051_agent_hierarchy.down.sql
ALTER TABLE `organizations`
  DROP KEY `idx_parent_agent`,
  DROP KEY `idx_org_type`,
  DROP COLUMN `parent_agent_id`,
  DROP COLUMN `org_type`;
