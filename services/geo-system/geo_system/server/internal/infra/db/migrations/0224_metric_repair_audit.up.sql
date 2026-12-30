-- Content-free audit for exceptional metric task repair; financial ledgers remain intact.
CREATE TABLE `metric_task_repair_audits` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `batch_hash` CHAR(64) NOT NULL,
  `action` VARCHAR(12) NOT NULL COMMENT 'purge|resume',
  `task_id` BIGINT UNSIGNED NOT NULL,
  `tenant_id` BIGINT UNSIGNED NOT NULL,
  `account_id` BIGINT UNSIGNED NOT NULL,
  `blocker_query_id` BIGINT UNSIGNED NOT NULL DEFAULT 0,
  `next_pending_query_id` BIGINT UNSIGNED NOT NULL DEFAULT 0,
  `original_status` VARCHAR(20) NOT NULL,
  `query_count` INT NOT NULL,
  `done_count` INT NOT NULL,
  `failed_count` INT NOT NULL,
  `running_count` INT NOT NULL,
  `pending_count` INT NOT NULL,
  `credit_transaction_count` INT NOT NULL,
  `revenue_share_count` INT NOT NULL,
  `billing_ref_type` VARCHAR(30) NOT NULL DEFAULT 'metric_task',
  `billing_ref_id` BIGINT UNSIGNED NOT NULL,
  `refund_policy` VARCHAR(20) NOT NULL COMMENT 'no_refund|unchanged',
  `created_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  PRIMARY KEY (`id`),
  UNIQUE KEY `uk_metric_repair_batch_task` (`batch_hash`, `task_id`),
  KEY `idx_metric_repair_task` (`task_id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci
  COMMENT='Exceptional metric task repair audit; no question or answer content';
