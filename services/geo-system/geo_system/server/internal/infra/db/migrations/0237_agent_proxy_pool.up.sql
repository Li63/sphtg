ALTER TABLE `organizations`
  ADD COLUMN `proxy_pool_enabled` TINYINT NOT NULL DEFAULT 0 COMMENT '代理商平台代理 IP 池授权';

CREATE TABLE `agent_proxy_pool` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `agent_id` BIGINT UNSIGNED NOT NULL,
  `proxy_id` BIGINT UNSIGNED NOT NULL,
  `created_by` BIGINT UNSIGNED NOT NULL DEFAULT 0,
  `created_at` DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
  PRIMARY KEY (`id`),
  UNIQUE KEY `uk_agent_proxy` (`agent_id`, `proxy_id`),
  KEY `idx_agent_proxy_proxy` (`proxy_id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;
