-- ============================================================================
-- 0085 · 批量生成集成「自动发布」
--
-- 需求:批量生成不再只是产文章,而是「文章正文 + 该篇所有配图(封面/插图)都完成后,
--       自动把这篇投放到媒体广场」。每篇独立触发(谁的图齐了先发谁,不等整批)。
--
-- 设计(出箱表 outbox):
--   - batch_tasks 增 auto_publish + publish_config(投放配置快照,结构同 meiti.AutomationExtra)。
--   - 新表 batch_publish_jobs:批量任务的每篇文章一条投放意图,状态机
--       pending → placed / skipped / failed。生成 worker 在文章入库 + 提交配图后写入 pending;
--       后台对账 loop 扫 pending,待该文章所有 image_gen_jobs 进终态后调 meiti.Place 投放。
--   - (batch_task_id, article_id) 唯一,保证每篇只投一次(幂等)。
-- ============================================================================

ALTER TABLE `batch_tasks`
  ADD COLUMN `auto_publish` TINYINT NOT NULL DEFAULT 0
    COMMENT '1=生成+配图完成后自动投放媒体广场' AFTER `status`,
  ADD COLUMN `publish_config` JSON NULL
    COMMENT '媒体广场投放配置快照(meiti.AutomationExtra:enabled/model_id/resource_ids/price_type/strategy/pick_count)' AFTER `auto_publish`;

CREATE TABLE `batch_publish_jobs` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `tenant_id` BIGINT UNSIGNED NOT NULL,
  `batch_task_id` BIGINT UNSIGNED NOT NULL,
  `article_id` BIGINT UNSIGNED NOT NULL,
  `status` VARCHAR(20) NOT NULL DEFAULT 'pending' COMMENT 'pending=待配图齐;placed=已投放;skipped=认证未过/无资源跳过;failed=投放失败',
  `attempts` INT NOT NULL DEFAULT 0 COMMENT '对账尝试次数(投放失败重试上限的依据)',
  `error_message` VARCHAR(500) NOT NULL DEFAULT '',
  `placed_at` TIMESTAMP NULL DEFAULT NULL,
  `created_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  `updated_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
  PRIMARY KEY (`id`),
  UNIQUE KEY `uk_batch_article` (`batch_task_id`, `article_id`),
  KEY `idx_status_updated` (`status`, `updated_at`),
  KEY `idx_tenant` (`tenant_id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci COMMENT='批量生成自动发布出箱表';
