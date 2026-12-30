-- 0054_agent_brandings.up.sql
-- 代理套牌品牌 + 二级域名/自有域名。
--
-- 每个代理(organizations.org_type='agent')一行。品牌按 host 解析:
--   1) custom_domain 命中(且 domain_verified_at 非空)→ 用该代理品牌
--   2) host = <subdomain>.<平台主域> → 用该代理品牌
--   3) 都不命中 → 平台默认品牌
--
-- 注:subdomain / custom_domain 的唯一性在 service 层校验(允许多行为空串,
-- 故不在 DB 层加 UNIQUE,以免空串互相冲突);仅建普通索引加速按 host 解析。
CREATE TABLE `agent_brandings` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `agent_tenant_id` BIGINT NOT NULL COMMENT '代理租户 id(organizations.id, org_type=agent)',
  `brand_name` VARCHAR(120) NOT NULL DEFAULT '' COMMENT '套牌品牌名',
  `logo_url` VARCHAR(500) NOT NULL DEFAULT '' COMMENT '品牌 logo URL',
  `theme_tokens_json` TEXT NULL COMMENT '主题 CSS 变量 JSON,如 {"primary":"#3b82f6"}',
  `subdomain` VARCHAR(63) NOT NULL DEFAULT '' COMMENT '二级域名标签(如 acme → acme.平台主域)',
  `custom_domain` VARCHAR(255) NOT NULL DEFAULT '' COMMENT '自有域名(完整 host),CNAME 到平台',
  `domain_verified_at` TIMESTAMP NULL DEFAULT NULL COMMENT '自有域名 DNS 校验通过时间',
  `created_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  `updated_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
  PRIMARY KEY (`id`),
  UNIQUE KEY `uk_agent` (`agent_tenant_id`),
  KEY `idx_subdomain` (`subdomain`),
  KEY `idx_custom_domain` (`custom_domain`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci COMMENT='代理套牌品牌与域名';
