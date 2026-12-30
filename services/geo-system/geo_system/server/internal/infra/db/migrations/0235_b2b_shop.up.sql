CREATE TABLE IF NOT EXISTS b2b_provider_configs (
    id BIGINT UNSIGNED NOT NULL PRIMARY KEY,
    base_url VARCHAR(512) NOT NULL DEFAULT 'https://api.huangye88.com',
    channel_id VARCHAR(100) NOT NULL DEFAULT '',
    username VARCHAR(120) NOT NULL DEFAULT '',
    password_cipher TEXT NULL,
    token_cache TEXT NULL,
    token_expires_at DATETIME NULL,
    global_enabled TINYINT NOT NULL DEFAULT 1,
    direct_portal_visible TINYINT NOT NULL DEFAULT 1,
    cost_open_cents BIGINT NOT NULL DEFAULT 0,
    cost_news_cents BIGINT NOT NULL DEFAULT 0,
    agent_open_cents BIGINT NOT NULL DEFAULT 2000,
    agent_news_cents BIGINT NOT NULL DEFAULT 300,
    direct_open_cents BIGINT NOT NULL DEFAULT 2000,
    direct_news_cents BIGINT NOT NULL DEFAULT 300,
    updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

INSERT IGNORE INTO b2b_provider_configs (id) VALUES (1);

CREATE TABLE IF NOT EXISTS b2b_agent_configs (
    id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
    agent_tenant_id BIGINT UNSIGNED NOT NULL,
    platform_agent_enabled TINYINT NOT NULL DEFAULT 1,
    override_agent_open_cents BIGINT NULL,
    override_agent_news_cents BIGINT NULL,
    portal_visible TINYINT NOT NULL DEFAULT 1,
    customer_open_cents BIGINT NULL,
    customer_news_cents BIGINT NULL,
    updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
    UNIQUE KEY uk_b2b_agent_tenant (agent_tenant_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS b2b_shops (
    id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
    tenant_id BIGINT UNSIGNED NOT NULL,
    hy_uid BIGINT UNSIGNED NOT NULL DEFAULT 0,
    hy_company_id BIGINT UNSIGNED NOT NULL DEFAULT 0,
    user_mobile VARCHAR(32) NOT NULL DEFAULT '',
    password_cipher TEXT NULL,
    status VARCHAR(20) NOT NULL DEFAULT 'unopened',
    company_name VARCHAR(255) NOT NULL DEFAULT '',
    category_id BIGINT UNSIGNED NOT NULL DEFAULT 0,
    area_id BIGINT UNSIGNED NOT NULL DEFAULT 0,
    company_payload_json JSON NULL,
    person_payload_json JSON NULL,
    seo_title TEXT NULL,
    seo_keyword TEXT NULL,
    seo_description TEXT NULL,
    logo_url TEXT NULL,
    banner_url TEXT NULL,
    personal_cert_status VARCHAR(20) NOT NULL DEFAULT 'unsubmitted',
    enterprise_cert_status VARCHAR(20) NOT NULL DEFAULT 'unsubmitted',
    open_order_id BIGINT UNSIGNED NOT NULL DEFAULT 0,
    opened_at DATETIME NULL,
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
    UNIQUE KEY uk_b2b_shops_tenant (tenant_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS b2b_news_articles (
    id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
    tenant_id BIGINT UNSIGNED NOT NULL,
    shop_id BIGINT UNSIGNED NOT NULL,
    source_article_id BIGINT UNSIGNED NOT NULL DEFAULT 0,
    publish_digest CHAR(64) CHARACTER SET ascii NOT NULL DEFAULT '',
    hy_news_id BIGINT UNSIGNED NOT NULL DEFAULT 0,
    subject VARCHAR(512) NOT NULL,
    surface TEXT NULL,
    tags TEXT NULL,
    content LONGTEXT NOT NULL,
    status VARCHAR(20) NOT NULL DEFAULT 'pending',
    error_msg VARCHAR(512) NOT NULL DEFAULT '',
    order_id BIGINT UNSIGNED NOT NULL DEFAULT 0,
    published_at DATETIME NULL,
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
    KEY idx_b2b_news_tenant (tenant_id, id),
    KEY idx_b2b_news_source (tenant_id, source_article_id, status),
    KEY idx_b2b_news_digest (tenant_id, publish_digest, status)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS b2b_orders (
    id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
    idem_key VARCHAR(192) COLLATE utf8mb4_bin NOT NULL,
    tenant_id BIGINT UNSIGNED NOT NULL,
    agent_tenant_id BIGINT UNSIGNED NOT NULL DEFAULT 0,
    biz_type VARCHAR(24) NOT NULL,
    ref_id BIGINT UNSIGNED NOT NULL,
    gross_cents BIGINT NOT NULL,
    platform_cost_cents BIGINT NOT NULL,
    super_profit_cents BIGINT NOT NULL,
    agent_profit_cents BIGINT NOT NULL,
    agent_recovery_cents BIGINT NOT NULL DEFAULT 0,
    status VARCHAR(20) NOT NULL DEFAULT 'paid',
    error_msg VARCHAR(512) NOT NULL DEFAULT '',
    operator_id BIGINT UNSIGNED NOT NULL DEFAULT 0,
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
    UNIQUE KEY uk_b2b_orders_idem (idem_key),
    KEY idx_b2b_orders_tenant (tenant_id, id),
    KEY idx_b2b_orders_agent (agent_tenant_id, id),
    KEY idx_b2b_orders_recovery (agent_tenant_id, agent_recovery_cents)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS b2b_dict_cache (
    id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
    cache_key VARCHAR(160) NOT NULL,
    payload_json JSON NOT NULL,
    updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
    UNIQUE KEY uk_b2b_dict_key (cache_key)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;
