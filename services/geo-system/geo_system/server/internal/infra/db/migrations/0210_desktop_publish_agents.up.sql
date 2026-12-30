-- 0210 · Desktop self-media execution. The server remains the authoritative
-- state store; the desktop owns only a renewable lease for one record.

ALTER TABLE `publish_records`
  ADD COLUMN `execution_channel` VARCHAR(16) NOT NULL DEFAULT 'online' AFTER `workflow_version`,
  ADD COLUMN `executor_revision` VARCHAR(40) NOT NULL DEFAULT '' AFTER `execution_channel`,
  ADD COLUMN `device_id` CHAR(36) NOT NULL DEFAULT '' AFTER `executor_revision`,
  ADD COLUMN `current_agent` VARCHAR(64) NOT NULL DEFAULT '' AFTER `device_id`,
  ADD COLUMN `current_step` VARCHAR(200) NOT NULL DEFAULT '' AFTER `current_agent`,
  ADD COLUMN `control_mode` VARCHAR(24) NOT NULL DEFAULT 'agent' AFTER `current_step`,
  ADD COLUMN `progress_percent` TINYINT UNSIGNED NOT NULL DEFAULT 0 AFTER `control_mode`,
  ADD COLUMN `event_sequence` BIGINT UNSIGNED NOT NULL DEFAULT 0 AFTER `progress_percent`,
  ADD COLUMN `last_heartbeat_at` DATETIME(3) NULL AFTER `event_sequence`,
  ADD COLUMN `manual_intervention_at` DATETIME(3) NULL AFTER `last_heartbeat_at`,
  ADD COLUMN `final_submit_started_at` DATETIME(3) NULL AFTER `manual_intervention_at`;

-- Older executors persisted final-submit evidence only in extra.submit_state or
-- in platform receipt fields while leaving the row failed. Preserve those rows
-- as immutable unknown results before any desktop/online worker can see them.
UPDATE `publish_records`
SET `final_submit_started_at` = COALESCE(`published_at`, `updated_at`, `created_at`)
WHERE `final_submit_started_at` IS NULL
  AND (
    JSON_UNQUOTE(JSON_EXTRACT(`extra`, '$.submit_state')) = 'final_submit_started'
    OR COALESCE(`platform_post_id`, '') <> ''
    OR COALESCE(`published_url`, '') <> ''
    OR `published_at` IS NOT NULL
    OR (`status` = 'failed' AND `error_code` IN ('unknown', 'submit_result_unknown'))
  );

-- IGNORE preserves safety on very old databases that already contain another
-- active row in the same generated unique slot. Such legacy failed rows still
-- retain final_submit_started_at and are blocked by runtime retry/delete gates;
-- the existing active row continues to occupy the dedup slot.
UPDATE IGNORE `publish_records`
SET `status` = 'unknown',
    `error_code` = 'submit_result_unknown',
    `error_message` = '历史记录存在最终提交或平台回执，结果需人工核验，禁止重试',
    `updated_at` = CURRENT_TIMESTAMP(3)
WHERE `status` IN ('pending', 'failed', 'running')
  AND `final_submit_started_at` IS NOT NULL;

CREATE INDEX `idx_publish_desktop_claim`
  ON `publish_records` (`tenant_id`, `execution_channel`, `status`, `scheduled_at`, `id`);

CREATE TABLE `desktop_publish_leases` (
  `id` CHAR(36) NOT NULL,
  `record_id` BIGINT NOT NULL,
  `tenant_id` BIGINT NOT NULL,
  `device_id` CHAR(36) NOT NULL,
  `attempt_id` VARCHAR(64) NOT NULL,
  `task_snapshot_digest` CHAR(64) NOT NULL DEFAULT '',
  `checkpoint_challenge` CHAR(64) NOT NULL DEFAULT '',
  `lease_until` DATETIME(3) NOT NULL,
  `last_heartbeat_at` DATETIME(3) NOT NULL,
  `cancel_requested` TINYINT(1) NOT NULL DEFAULT 0,
  `created_at` DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  `updated_at` DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  PRIMARY KEY (`id`),
  UNIQUE KEY `uk_desktop_publish_record` (`record_id`),
  UNIQUE KEY `uk_desktop_publish_device` (`tenant_id`, `device_id`),
  KEY `idx_desktop_publish_device_expiry` (`tenant_id`, `device_id`, `lease_until`),
  KEY `idx_desktop_publish_expiry` (`lease_until`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE `desktop_publish_events` (
  `id` BIGINT NOT NULL AUTO_INCREMENT,
  `record_id` BIGINT NOT NULL,
  `tenant_id` BIGINT NOT NULL,
  `attempt_id` VARCHAR(64) NOT NULL,
  `lease_id` CHAR(36) NOT NULL,
  `event_sequence` BIGINT UNSIGNED NOT NULL,
  `agent_name` VARCHAR(64) NOT NULL DEFAULT '',
  `event_type` VARCHAR(40) NOT NULL,
  `control_mode` VARCHAR(24) NOT NULL DEFAULT 'agent',
  `payload` JSON NULL,
  `occurred_at` DATETIME(3) NOT NULL,
  `created_at` DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  PRIMARY KEY (`id`),
  UNIQUE KEY `uk_desktop_publish_event` (`record_id`, `attempt_id`, `event_sequence`),
  KEY `idx_desktop_publish_event_lease` (`lease_id`, `event_sequence`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

-- Keep only the newest active device for each tenant before adding the
-- generated unique slot. New registrations revoke the previous device first.
UPDATE `desktop_devices` d
JOIN `users` u ON u.`id` = d.`user_id` AND u.`tenant_id` = d.`tenant_id`
SET d.`revoked_at` = CURRENT_TIMESTAMP,
    d.`updated_at` = CURRENT_TIMESTAMP
WHERE d.`revoked_at` IS NULL
  AND u.`role` <> 'org_admin';

UPDATE `desktop_devices` older
JOIN `desktop_devices` newer
  ON newer.`tenant_id` = older.`tenant_id`
 AND newer.`revoked_at` IS NULL
 AND older.`revoked_at` IS NULL
 AND (newer.`created_at` > older.`created_at`
      OR (newer.`created_at` = older.`created_at` AND newer.`id` > older.`id`))
SET older.`revoked_at` = CURRENT_TIMESTAMP,
    older.`updated_at` = CURRENT_TIMESTAMP;

ALTER TABLE `desktop_devices`
  ADD COLUMN `active_tenant_id` BIGINT
    GENERATED ALWAYS AS (CASE WHEN `revoked_at` IS NULL THEN `tenant_id` ELSE NULL END) STORED,
  ADD UNIQUE KEY `uk_desktop_active_tenant` (`active_tenant_id`);
