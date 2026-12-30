-- ============================================================================
-- 0027 · AI 生图任务表
--
-- 背景:
--   /portal/gallery/ai-image 老接口是 HTTP 同步阻塞调 imagegen,内部轮询多米
--   3-10 分钟,前端 axios 30s 就 ECONNABORTED 弹"网络不畅"。
--
-- 改造:
--   把生图统一改成"任务表 + 后台 worker + 前端轮询"模型,前端立即拿到 job_id
--   就能离开页面,后端 goroutine 跑完写回 result_url + 可选落图库 + 可选回写
--   article.cover_url。articlecover 自动配封面也归并进来,统一可观测。
--
-- 字段说明见列注释。
-- ============================================================================

CREATE TABLE `image_gen_jobs` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `tenant_id` BIGINT UNSIGNED NOT NULL,
  `user_id` BIGINT UNSIGNED NOT NULL DEFAULT 0 COMMENT '0=系统触发(如自动化执行器配封面)',
  `scene` VARCHAR(32) NOT NULL COMMENT 'gallery=用户在图库主动点;article_cover=文章封面(自动或手动)',
  `related_id` BIGINT UNSIGNED NOT NULL DEFAULT 0 COMMENT '关联资源 id,article_cover 场景为 article_id',
  `prompt_raw` TEXT NOT NULL COMMENT '用户原始输入或文章标题',
  `prompt_enhanced` TEXT NOT NULL COMMENT 'LLM 改写后的最终 prompt',
  `refs` JSON NULL COMMENT '参考图 URL 列表(如企业 Logo)',
  `size` VARCHAR(32) NOT NULL DEFAULT '' COMMENT '如 1024x1024 / 16:9 / auto',
  `quality` VARCHAR(16) NOT NULL DEFAULT '' COMMENT 'low/medium/high',
  `auto_save` TINYINT(1) NOT NULL DEFAULT 1 COMMENT '完成后是否自动入图库',
  `status` VARCHAR(16) NOT NULL DEFAULT 'pending' COMMENT 'pending/running/succeeded/failed/cancelled',
  `progress` TINYINT UNSIGNED NOT NULL DEFAULT 0 COMMENT '0-100,粗粒度',
  `result_url` VARCHAR(500) NOT NULL DEFAULT '' COMMENT '本地化后的图片 URL',
  `media_id` BIGINT UNSIGNED NOT NULL DEFAULT 0 COMMENT 'auto_save=1 落库后的 media id',
  `duomi_task_id` VARCHAR(64) NOT NULL DEFAULT '' COMMENT '多米外部任务号,客服排查用',
  `error_message` VARCHAR(500) NOT NULL DEFAULT '' COMMENT '失败时的用户可读信息,不含模型/token',
  `started_at` TIMESTAMP NULL DEFAULT NULL,
  `completed_at` TIMESTAMP NULL DEFAULT NULL,
  `created_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  `updated_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
  PRIMARY KEY (`id`),
  KEY `idx_tenant_status_created` (`tenant_id`, `status`, `created_at`),
  KEY `idx_tenant_scene_related` (`tenant_id`, `scene`, `related_id`, `status`),
  KEY `idx_status_updated` (`status`, `updated_at`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci COMMENT='AI 生图任务';
