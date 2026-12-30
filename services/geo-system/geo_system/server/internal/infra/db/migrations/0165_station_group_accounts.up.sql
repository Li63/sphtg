-- 0165 · 站群接入账号(url+key)
-- 中心/代理/节点各可配多个站群实例账号；api_key 用 master_key(AAD=station-group) 加密存储。
CREATE TABLE `station_group_accounts` (
  `id`             BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `owner_scope`    VARCHAR(16)  NOT NULL DEFAULT 'central' COMMENT 'central|agent|node',
  `owner_id`       BIGINT UNSIGNED NOT NULL DEFAULT 0 COMMENT 'agent 组织 id；central=0',
  `name`           VARCHAR(120) NOT NULL DEFAULT '',
  `base_url`       VARCHAR(255) NOT NULL DEFAULT '' COMMENT 'web_group 实例地址',
  `api_key_cipher` TEXT         NOT NULL COMMENT 'AES-256-GCM(AAD=station-group)',
  `status`         TINYINT(1)   NOT NULL DEFAULT 1 COMMENT '0停用 1启用',
  `last_health_at` TIMESTAMP    NULL DEFAULT NULL,
  `created_at`     TIMESTAMP    NOT NULL DEFAULT CURRENT_TIMESTAMP,
  `updated_at`     TIMESTAMP    NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
  `deleted_at`     TIMESTAMP    NULL DEFAULT NULL,
  PRIMARY KEY (`id`),
  KEY `idx_owner` (`owner_scope`, `owner_id`),
  KEY `idx_deleted` (`deleted_at`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci COMMENT='站群接入账号(url+key)';
