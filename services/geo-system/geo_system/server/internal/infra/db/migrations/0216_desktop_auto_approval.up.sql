ALTER TABLE `desktop_publish_leases`
  ADD COLUMN `final_submit_mode` VARCHAR(16) NOT NULL DEFAULT 'manual_final' AFTER `attempt_id`;

CREATE TABLE `desktop_platform_auto_approval_events` (
  `id` BIGINT NOT NULL AUTO_INCREMENT,
  `platform_code` VARCHAR(40) NOT NULL,
  `status` VARCHAR(16) NOT NULL,
  `minimum_executor_revision` VARCHAR(40) NOT NULL DEFAULT '',
  `evidence_url` VARCHAR(500) NOT NULL DEFAULT '',
  `evidence_sha256` CHAR(64) NOT NULL DEFAULT '',
  `reason` VARCHAR(500) NOT NULL DEFAULT '',
  `canary_record_id` BIGINT NOT NULL DEFAULT 0,
  `actor_user_id` BIGINT NOT NULL,
  `created_at` DATETIME(3) NOT NULL,
  PRIMARY KEY (`id`),
  KEY `idx_desktop_auto_approval_platform` (`platform_code`, `id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

CREATE TABLE `desktop_platform_auto_approval_states` (
  `platform_code` VARCHAR(40) NOT NULL,
  `status` VARCHAR(16) NOT NULL DEFAULT 'revoked',
  `event_id` BIGINT NOT NULL DEFAULT 0,
  `updated_at` DATETIME(3) NOT NULL,
  PRIMARY KEY (`platform_code`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

CREATE TABLE `desktop_auto_canary_confirmation_events` (
  `id` BIGINT NOT NULL AUTO_INCREMENT,
  `platform_code` VARCHAR(40) NOT NULL,
  `canary_record_id` BIGINT NOT NULL,
  `manual_review_event_id` BIGINT NOT NULL,
  `actor_user_id` BIGINT NOT NULL,
  `observation_started_at` DATETIME(3) NOT NULL,
  `created_at` DATETIME(3) NOT NULL,
  PRIMARY KEY (`id`),
  KEY `idx_desktop_auto_canary_platform` (`platform_code`, `id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
