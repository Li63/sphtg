-- 代理供应商月度流量快照。
-- 供应商没有实时用量 API 时由超管手工录入；按代理 + 计费周期保留历史。
CREATE TABLE `proxy_usage_snapshots` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `proxy_id` BIGINT UNSIGNED NOT NULL,
  `period_start` DATE NOT NULL,
  `period_end` DATE DEFAULT NULL,
  `quota_gb` DECIMAL(12,4) NOT NULL,
  `used_gb` DECIMAL(12,4) NOT NULL,
  `captured_at` DATETIME NOT NULL,
  `note` VARCHAR(500) NOT NULL DEFAULT '',
  `updated_by` BIGINT UNSIGNED NOT NULL DEFAULT 0,
  `created_at` DATETIME NOT NULL,
  `updated_at` DATETIME NOT NULL,
  PRIMARY KEY (`id`),
  UNIQUE KEY `uk_proxy_period` (`proxy_id`, `period_start`),
  KEY `idx_proxy_period` (`proxy_id`, `period_start`),
  KEY `idx_period_start` (`period_start`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;
