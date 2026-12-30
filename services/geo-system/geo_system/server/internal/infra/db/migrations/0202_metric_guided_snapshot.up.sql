-- 0202 · 可见度结果快照与任务归档
--
-- metric_queries 继续承载所有看板的“最终结果投影”；首轮未自然命中时，
-- 同一会话第二轮的完整审计证据独立保存到 metric_guided_snapshots。

ALTER TABLE `metric_tasks`
  ADD COLUMN `archived_at` TIMESTAMP NULL DEFAULT NULL AFTER `completed_at`,
  ADD KEY `idx_metric_tasks_tenant_archived_created` (`tenant_id`, `archived_at`, `created_at`);

ALTER TABLE `metric_queries`
  ADD COLUMN `result_mode` VARCHAR(24) NOT NULL DEFAULT 'natural' AFTER `mentioned_brand`,
  ADD COLUMN `guidance_brand_name` VARCHAR(200) NOT NULL DEFAULT '' AFTER `result_mode`,
  ADD KEY `idx_metric_queries_tenant_result` (`tenant_id`, `eval_kind`, `status`, `result_mode`, `completed_at`);

CREATE TABLE `metric_guided_snapshots` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `tenant_id` BIGINT UNSIGNED NOT NULL,
  `task_id` BIGINT UNSIGNED NOT NULL,
  `query_id` BIGINT UNSIGNED NOT NULL,
  `platform_code` VARCHAR(40) NOT NULL,
  `account_id` BIGINT UNSIGNED NOT NULL DEFAULT 0,
  `enterprise_name` VARCHAR(200) NOT NULL,
  `question` TEXT NOT NULL,
  `natural_response_text` MEDIUMTEXT NULL,
  `natural_citations` JSON NULL,
  `natural_mentioned` TINYINT(1) NOT NULL DEFAULT 0,
  `natural_duration_ms` INT NOT NULL DEFAULT 0,
  `natural_mention_rank` INT NOT NULL DEFAULT 0,
  `guidance_prompt` TEXT NOT NULL,
  `guided_response_text` MEDIUMTEXT NULL,
  `guided_citations` JSON NULL,
  `guided_mentioned` TINYINT(1) NOT NULL DEFAULT 0,
  `guided_duration_ms` INT NOT NULL DEFAULT 0,
  `guided_mention_rank` INT NOT NULL DEFAULT 0,
  `guided_error_code` VARCHAR(64) NOT NULL DEFAULT '',
  `status` VARCHAR(20) NOT NULL COMMENT 'succeeded/failed',
  `error` VARCHAR(500) NOT NULL DEFAULT '',
  `content_hash` VARCHAR(64) NOT NULL DEFAULT '',
  `captured_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  `created_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  `updated_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
  PRIMARY KEY (`id`),
  UNIQUE KEY `uk_metric_guided_snapshots_query` (`query_id`),
  KEY `idx_metric_guided_snapshots_tenant_time` (`tenant_id`, `captured_at`),
  KEY `idx_metric_guided_snapshots_task` (`task_id`, `id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci COMMENT='测效果同会话引导结果审计快照';
