-- 0190 · 待开放自媒体平台真站验收的一次性提交凭证。
--
-- publish_records 的 active_slot 会在 failed 时释放，且普通失败记录允许删除/重试；
-- 真站验收不能采用该语义，因为点击平台提交后即使超时或结果未知也绝不能再次点击。
-- 本表以业务四元组永久占位，并通过 record_id 外键阻止验收记录被硬删。
CREATE TABLE `selfmedia_acceptance_attempts` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `tenant_id` BIGINT UNSIGNED NOT NULL,
  `platform_code` VARCHAR(40) NOT NULL,
  `account_id` BIGINT UNSIGNED NOT NULL,
  `article_id` BIGINT UNSIGNED NOT NULL,
  `record_id` BIGINT UNSIGNED NOT NULL,
  `status` VARCHAR(20) NOT NULL DEFAULT 'running',
  `created_by` BIGINT UNSIGNED NOT NULL DEFAULT 0,
  `created_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  `updated_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
  PRIMARY KEY (`id`),
  UNIQUE KEY `uk_selfmedia_acceptance_target` (`tenant_id`, `platform_code`, `account_id`, `article_id`),
  UNIQUE KEY `uk_selfmedia_acceptance_record` (`record_id`),
  KEY `idx_selfmedia_acceptance_tenant` (`tenant_id`, `created_at`),
  CONSTRAINT `fk_selfmedia_acceptance_record`
    FOREIGN KEY (`record_id`) REFERENCES `publish_records` (`id`) ON DELETE RESTRICT
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci
  COMMENT='待开放自媒体平台一次性真站验收凭证';
