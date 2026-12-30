ALTER TABLE `publish_records`
  ADD COLUMN `manual_attempt_no` INT UNSIGNED NOT NULL DEFAULT 0 AFTER `attempt_id`;

CREATE TABLE `selfmedia_manual_record_events` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `tenant_id` BIGINT UNSIGNED NOT NULL,
  `record_id` BIGINT UNSIGNED NOT NULL,
  `attempt_no` INT UNSIGNED NOT NULL,
  `action` VARCHAR(20) NOT NULL,
  `review_id` BIGINT UNSIGNED NOT NULL DEFAULT 0,
  `actor_user_id` BIGINT UNSIGNED NOT NULL,
  `had_final_submit_evidence` TINYINT(1) NOT NULL DEFAULT 0,
  `record_snapshot` JSON NOT NULL,
  `created_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  PRIMARY KEY (`id`),
  UNIQUE KEY `uk_manual_record_attempt_action` (`record_id`, `attempt_no`, `action`),
  KEY `idx_manual_record_history` (`record_id`, `had_final_submit_evidence`),
  KEY `idx_manual_tenant_record` (`tenant_id`, `record_id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;
