-- 0177 · 站群企业分配远端同步状态
-- 远端成功才 active；失败保留错误，管理端重复分配即可重试。
ALTER TABLE `tenant_station_group`
  ADD COLUMN `sync_status` VARCHAR(16) NOT NULL DEFAULT 'error'
    COMMENT 'syncing|active|error；升级存量须重新分配确认远端成功' AFTER `status`,
  ADD COLUMN `sync_error` VARCHAR(1000) NOT NULL DEFAULT '升级后待重新同步'
    COMMENT '最近一次远端同步错误' AFTER `sync_status`,
  ADD KEY `idx_tenant_active` (`tenant_id`, `status`, `sync_status`);
