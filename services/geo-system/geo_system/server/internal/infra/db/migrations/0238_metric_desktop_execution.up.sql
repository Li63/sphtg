ALTER TABLE metric_tasks
    ADD COLUMN execution_channel VARCHAR(16) NOT NULL DEFAULT 'online' AFTER status;

CREATE TABLE metric_desktop_leases (
    id VARCHAR(64) PRIMARY KEY,
    query_id BIGINT UNSIGNED NOT NULL,
    task_id BIGINT UNSIGNED NOT NULL,
    tenant_id BIGINT UNSIGNED NOT NULL,
    device_id VARCHAR(64) NOT NULL,
    executor_revision VARCHAR(40) NOT NULL DEFAULT '',
    status VARCHAR(20) NOT NULL DEFAULT 'active',
    lease_expires_at DATETIME NOT NULL,
    created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
    KEY idx_metric_lease_query (query_id, status),
    KEY idx_metric_lease_exp (status, lease_expires_at),
    KEY idx_metric_lease_tenant (tenant_id, status, lease_expires_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;
