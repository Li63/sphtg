CREATE TABLE `article_shares` (
  `id` BIGINT NOT NULL AUTO_INCREMENT,
  `tenant_id` BIGINT NOT NULL,
  `article_id` BIGINT NOT NULL,
  `token_hash` CHAR(64) NOT NULL,
  `created_by` BIGINT NOT NULL DEFAULT 0,
  `expires_at` DATETIME(3) NOT NULL,
  `revoked_at` DATETIME(3) NULL,
  `created_at` DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  PRIMARY KEY (`id`),
  UNIQUE KEY `uk_article_shares_token_hash` (`token_hash`),
  KEY `idx_article_shares_article` (`tenant_id`, `article_id`, `created_at`),
  KEY `idx_article_shares_expiry` (`expires_at`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;
