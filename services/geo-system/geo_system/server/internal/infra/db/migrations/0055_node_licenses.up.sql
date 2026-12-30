-- 0055_node_licenses.up.sql
-- 代理独立部署(联邦节点)的授权:超管为某代理签发 license,节点用它向中心鉴权。
--
-- license_key 是随机密钥(节点放 config,请求中心时带 X-Node-License 头)。
-- 节点拉取发布包更新、以及后续联邦计量(算力/媒体/分账)都需通过 license 校验。
CREATE TABLE `node_licenses` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `license_key` VARCHAR(64) NOT NULL COMMENT '随机授权密钥(节点鉴权用)',
  `agent_tenant_id` BIGINT NOT NULL COMMENT '归属代理租户 id',
  `label` VARCHAR(120) NOT NULL DEFAULT '' COMMENT '备注(部署名/用途)',
  `status` VARCHAR(20) NOT NULL DEFAULT 'active' COMMENT 'active/revoked',
  `node_version` VARCHAR(40) NOT NULL DEFAULT '' COMMENT '节点上报的当前版本',
  `last_seen_at` TIMESTAMP NULL DEFAULT NULL COMMENT '节点最近一次回连时间',
  `last_seen_ip` VARCHAR(64) NOT NULL DEFAULT '' COMMENT '节点最近回连 IP',
  `expires_at` TIMESTAMP NULL DEFAULT NULL COMMENT '可选到期时间(NULL=永久)',
  `created_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  `updated_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
  PRIMARY KEY (`id`),
  UNIQUE KEY `uk_license_key` (`license_key`),
  KEY `idx_agent` (`agent_tenant_id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci COMMENT='联邦节点授权';
