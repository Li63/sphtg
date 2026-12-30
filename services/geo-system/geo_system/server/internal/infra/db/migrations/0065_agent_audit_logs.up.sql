-- ============================================================================
-- 0065 · 代理操作审计日志。
--
-- 由 agentG 审计中间件对「成功的写请求(POST/PUT/PATCH/DELETE)」自动落库:
-- 记录操作者、所属代理、动作(HTTP 方法 + 路径)、状态码、来源 IP。
-- 代理只看本代理(agent_tenant_id 过滤),超管看全部(带归属代理名)。
-- ============================================================================
CREATE TABLE `agent_audit_logs` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `actor_user_id` BIGINT UNSIGNED NOT NULL DEFAULT 0 COMMENT '操作者用户 id',
  `agent_tenant_id` BIGINT UNSIGNED NOT NULL DEFAULT 0 COMMENT '操作者所属代理租户 id',
  `action` VARCHAR(16) NOT NULL DEFAULT '' COMMENT 'HTTP 方法(POST/PUT/PATCH/DELETE)',
  `path` VARCHAR(255) NOT NULL DEFAULT '' COMMENT '请求路径',
  `status` INT NOT NULL DEFAULT 0 COMMENT 'HTTP 状态码',
  `ip` VARCHAR(45) NOT NULL DEFAULT '' COMMENT '来源 IP',
  `created_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  PRIMARY KEY (`id`),
  KEY `idx_agent_created` (`agent_tenant_id`, `created_at`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci COMMENT='代理操作审计日志';
