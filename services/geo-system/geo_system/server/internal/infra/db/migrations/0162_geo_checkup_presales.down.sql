ALTER TABLE `geo_checkups`
  DROP COLUMN `industry`,
  MODIFY COLUMN `agent_tenant_id` BIGINT NOT NULL
    COMMENT '发起方:中心代理的 organizations.id;节点/超管发起=0',
  MODIFY COLUMN `customer_tenant_id` BIGINT NOT NULL
    COMMENT '目标企业 organizations.id(任务归属租户)';
