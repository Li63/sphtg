CREATE TABLE `douyin_life_bindings` (
  `tenant_id` BIGINT NOT NULL,
  `group_id` VARCHAR(32) NOT NULL,
  `group_name` VARCHAR(255) NOT NULL DEFAULT '',
  `credentials_cipher` MEDIUMTEXT NOT NULL,
  `status` VARCHAR(16) NOT NULL DEFAULT 'active',
  `created_at` DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  `updated_at` DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  PRIMARY KEY (`tenant_id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;
