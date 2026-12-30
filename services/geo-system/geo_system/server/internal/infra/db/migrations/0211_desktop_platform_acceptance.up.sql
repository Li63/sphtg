CREATE TABLE `desktop_platform_acceptance_events` (
  `id` BIGINT NOT NULL AUTO_INCREMENT,
  `platform_code` VARCHAR(40) NOT NULL,
  `status` VARCHAR(16) NOT NULL,
  `minimum_executor_revision` VARCHAR(40) NOT NULL DEFAULT '',
  `evidence_url` VARCHAR(500) NOT NULL DEFAULT '',
  `evidence_sha256` CHAR(64) NOT NULL DEFAULT '',
  `reason` VARCHAR(500) NOT NULL DEFAULT '',
  `actor_user_id` BIGINT NOT NULL,
  `created_at` DATETIME(3) NOT NULL,
  PRIMARY KEY (`id`),
  KEY `idx_desktop_acceptance_platform` (`platform_code`, `id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
