-- ============================================================================
-- 0069 · organizations 新增「迁出状态」字段(独立部署数据迁移用)。
--
-- 代理开通独立部署后,可把名下企业客户数据迁到自己的 node 节点。迁移成功并对账通过后,
-- 中心把该企业标 migrated:禁止其在中心登录、数据转只读归档,宽限期后清理。
--   migration_status: ''=正常(默认) | 'migrated'=已迁出到 node(中心只读 + 禁登录)
--   migrated_at:      迁出确认时间(NULL=未迁出)
-- 仅对 org_type='enterprise' 行有意义;默认空,存量企业升级后不受影响。
-- ============================================================================
ALTER TABLE `organizations`
  ADD COLUMN `migration_status` VARCHAR(20) NOT NULL DEFAULT ''
    COMMENT '迁出状态;空=正常 migrated=已迁出到node(中心只读禁登录)' AFTER `node_deploy_enabled`,
  ADD COLUMN `migrated_at` DATETIME NULL
    COMMENT '迁出到node的确认时间;NULL=未迁出' AFTER `migration_status`;
