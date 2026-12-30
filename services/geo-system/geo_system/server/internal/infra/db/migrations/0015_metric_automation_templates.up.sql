-- ============================================================================
-- 0015 · 自动评测任务模板
--
-- 类比 automation_templates(文章自动发布):
--   1) 企业用户在 portal 创建模板,填好品牌信息 + cron
--   2) review_status=pending,需超管在 admin 端审核
--   3) approved 且 enabled=1 → metric scheduler 按 cron 自动派发 metric_tasks
--   4) rejected → 模板冻结,不会跑
--
-- 这个表与 metric_tasks 关系:
--   metric_tasks 是"已经发起的一次扫描记录",一次性;
--   metric_automation_templates 是"定时发起 metric_tasks 的配方",可循环触发。
-- ============================================================================

CREATE TABLE `metric_automation_templates` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `tenant_id` BIGINT UNSIGNED NOT NULL,
  `name` VARCHAR(200) NOT NULL,
  `description` VARCHAR(500) NOT NULL DEFAULT '',

  -- 业务输入(与 metric_tasks 同源)
  `brand_name` VARCHAR(120) NOT NULL DEFAULT '',
  `brand_aliases` JSON NULL,
  `product_description` VARCHAR(500) NOT NULL DEFAULT '',
  `brand_description` TEXT NULL,
  `region` VARCHAR(80) NOT NULL DEFAULT '',
  `source_url` VARCHAR(500) NOT NULL DEFAULT '',
  `conversion_goal_id` BIGINT UNSIGNED NOT NULL DEFAULT 0,
  `extra_params` JSON NULL,
  `platforms` VARCHAR(200) NOT NULL,
  `question_count` INT NOT NULL DEFAULT 5,
  `knowledge_base_ids` JSON NULL,

  -- 调度
  `schedule_cron` VARCHAR(80) NOT NULL COMMENT '5 段 cron 表达式,如 0 9 * * 1 = 每周一 09:00',
  `last_run_at` TIMESTAMP NULL DEFAULT NULL,
  `next_run_at` TIMESTAMP NULL DEFAULT NULL COMMENT 'scheduler 计算下次触发时间',

  -- 审核状态机
  `review_status` VARCHAR(20) NOT NULL DEFAULT 'pending' COMMENT 'pending/approved/rejected',
  `review_note` VARCHAR(500) NOT NULL DEFAULT '',
  `reviewed_by` BIGINT UNSIGNED NOT NULL DEFAULT 0,
  `reviewed_at` TIMESTAMP NULL DEFAULT NULL,
  `enabled` TINYINT NOT NULL DEFAULT 0 COMMENT '审核通过 + 用户启用才会跑',

  `created_by` BIGINT UNSIGNED NOT NULL DEFAULT 0,
  `created_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  `updated_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
  `deleted_at` TIMESTAMP NULL DEFAULT NULL,

  PRIMARY KEY (`id`),
  KEY `idx_tenant_review` (`tenant_id`, `review_status`, `deleted_at`),
  KEY `idx_next_run` (`enabled`, `review_status`, `next_run_at`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci COMMENT='自动测效果任务模板';
