-- ============================================================================
-- 0012 · 测效果(metric)domain
--
-- 业务目标:让企业用户在站内一键扫码登录自己的豆包/DeepSeek,系统按多维度
-- AI 智能生成问题去问 AI 平台,截图 + 抓答复文本,出多维评分报告与时间趋势。
--
-- 5 张表:
--   metric_tasks            任务主表(一次扫描行为)
--   metric_questions        AI 按维度生成的问题列表(由用户编辑后开跑)
--   metric_queries          每个问题×每个平台一条执行记录(截图 + 答复)
--   metric_reports          任务跑完后的多维分析报告
--   metric_login_sessions   扫码登录的临时会话(承载二维码 + 状态)
--
-- 时间维度趋势 = 同 tenant 下"相同维度签名"的 metric_queries 跨 task 聚合,
-- 不再单独建趋势表(保持表结构简洁,聚合在 service 层算)。
-- ============================================================================

CREATE TABLE `metric_tasks` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `tenant_id` BIGINT UNSIGNED NOT NULL,
  `name` VARCHAR(200) NOT NULL,
  `conversion_goal_id` BIGINT UNSIGNED NOT NULL DEFAULT 0 COMMENT '关联 conversion_goals.id;0=未关联',
  `extra_params` JSON NULL COMMENT '用户填写的额外目标参数(关键效果/价格段/受众等)',
  `platforms` VARCHAR(200) NOT NULL COMMENT '逗号分隔 platform_code,如 doubao,deepseek',
  `question_count` INT NOT NULL DEFAULT 5 COMMENT '生成的问题数(<=20)',
  `knowledge_base_ids` JSON NULL COMMENT '本次 RAG 用到的 knowledge_base id 列表',
  `status` VARCHAR(20) NOT NULL DEFAULT 'pending' COMMENT 'pending/queued/running/analyzing/done/failed/cancelled',
  `stage` VARCHAR(20) NOT NULL DEFAULT '' COMMENT 'questions/asking/analyzing/done',
  `progress` TINYINT UNSIGNED NOT NULL DEFAULT 0 COMMENT '0-100',
  `overall_score` INT NOT NULL DEFAULT 0 COMMENT '0-100;冗余 report 的 overall_score 便于列表排序',
  `scheduled_at` TIMESTAMP NULL DEFAULT NULL COMMENT '智能调度的预定开跑时间',
  `started_at` TIMESTAMP NULL DEFAULT NULL,
  `completed_at` TIMESTAMP NULL DEFAULT NULL,
  `error` VARCHAR(500) NOT NULL DEFAULT '',
  `created_by` BIGINT UNSIGNED NOT NULL DEFAULT 0,
  `created_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  `updated_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
  `deleted_at` TIMESTAMP NULL DEFAULT NULL,
  PRIMARY KEY (`id`),
  KEY `idx_tenant_status` (`tenant_id`, `status`, `deleted_at`),
  KEY `idx_scheduled` (`status`, `scheduled_at`),
  KEY `idx_tenant_created` (`tenant_id`, `created_at`, `deleted_at`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci COMMENT='测效果任务';

CREATE TABLE `metric_questions` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `task_id` BIGINT UNSIGNED NOT NULL,
  `tenant_id` BIGINT UNSIGNED NOT NULL COMMENT '冗余 task.tenant_id,方便跨 task 聚合时少 join',
  `dimension` VARCHAR(60) NOT NULL COMMENT '维度:行业认知/功能场景/用户群体/竞品比较/价格区间/口碑反馈/...',
  `question` TEXT NOT NULL COMMENT '提问全文,**不包含企业主体名**',
  `intent` VARCHAR(500) NOT NULL DEFAULT '' COMMENT 'LLM 给出的提问意图,便于人工核对',
  `position` INT NOT NULL DEFAULT 0 COMMENT '在任务内的展示顺序',
  `dimension_signature` VARCHAR(64) NOT NULL DEFAULT '' COMMENT 'lower(dimension)+normalized(question) 的 hash,用于跨 task 时间趋势聚合',
  `created_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  PRIMARY KEY (`id`),
  KEY `idx_task` (`task_id`, `position`),
  KEY `idx_tenant_signature` (`tenant_id`, `dimension_signature`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci COMMENT='测效果任务的提问词';

CREATE TABLE `metric_queries` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `task_id` BIGINT UNSIGNED NOT NULL,
  `tenant_id` BIGINT UNSIGNED NOT NULL COMMENT '冗余便于按租户聚合',
  `question_id` BIGINT UNSIGNED NOT NULL,
  `platform_code` VARCHAR(40) NOT NULL COMMENT 'doubao/deepseek/...',
  `account_id` BIGINT UNSIGNED NOT NULL COMMENT '关联 platform_accounts.id',
  `proxy_id` BIGINT UNSIGNED NOT NULL DEFAULT 0 COMMENT '关联 proxy_pool.id;0=未走代理',
  `status` VARCHAR(20) NOT NULL DEFAULT 'pending' COMMENT 'pending/running/done/failed/skipped',
  `screenshot_path` VARCHAR(500) NOT NULL DEFAULT '' COMMENT '相对 storage 的路径',
  `response_text` MEDIUMTEXT COMMENT 'AI 答复的清洗后纯文本',
  `mentioned_brand` TINYINT(1) NOT NULL DEFAULT 0 COMMENT '答复中是否提到了本企业品牌',
  `mention_rank` INT NOT NULL DEFAULT 0 COMMENT '品牌首次出现的字符位置;0=未提到',
  `duration_ms` INT NOT NULL DEFAULT 0,
  `error` VARCHAR(500) NOT NULL DEFAULT '',
  `started_at` TIMESTAMP NULL DEFAULT NULL,
  `completed_at` TIMESTAMP NULL DEFAULT NULL,
  `created_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  PRIMARY KEY (`id`),
  KEY `idx_task_status` (`task_id`, `status`),
  KEY `idx_tenant_question` (`tenant_id`, `question_id`, `platform_code`, `created_at`),
  KEY `idx_account_created` (`account_id`, `created_at`) COMMENT '用于按账号查最近活动时间,防封号节流'
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci COMMENT='测效果任务的单次询问执行记录';

CREATE TABLE `metric_reports` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `task_id` BIGINT UNSIGNED NOT NULL,
  `tenant_id` BIGINT UNSIGNED NOT NULL,
  `overall_score` INT NOT NULL DEFAULT 0 COMMENT '0-100 综合分',
  `dimensions` JSON NOT NULL COMMENT '[{dimension, score, evidence, weight}]',
  `competitors` JSON NOT NULL COMMENT '[{name, mention_count, avg_position, share}]',
  `brand_visibility` JSON NOT NULL COMMENT '{rate, avg_rank, by_platform}',
  `sentiment` JSON NULL COMMENT '{positive, neutral, negative}',
  `keyword_coverage` JSON NULL COMMENT '[{keyword, hits, by_platform}]',
  `suggestions` JSON NOT NULL COMMENT '[{title, detail, priority}]',
  `summary_md` MEDIUMTEXT NOT NULL,
  `created_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  `updated_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
  PRIMARY KEY (`id`),
  UNIQUE KEY `uk_task` (`task_id`),
  KEY `idx_tenant_created` (`tenant_id`, `created_at`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci COMMENT='测效果任务的多维度分析报告';

CREATE TABLE `metric_login_sessions` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `tenant_id` BIGINT UNSIGNED NOT NULL,
  `platform_code` VARCHAR(40) NOT NULL,
  `account_id` BIGINT UNSIGNED NOT NULL DEFAULT 0 COMMENT '登录成功后写入',
  `status` VARCHAR(20) NOT NULL DEFAULT 'waiting' COMMENT 'waiting/scanned/success/expired/failed',
  `qrcode_image` MEDIUMTEXT NOT NULL COMMENT 'base64 编码的 PNG;空表示页面渲染未完成',
  `qrcode_updated_at` TIMESTAMP NULL DEFAULT NULL COMMENT '二维码截图刷新时间',
  `proxy_id` BIGINT UNSIGNED NOT NULL DEFAULT 0,
  `worker_id` VARCHAR(64) NOT NULL DEFAULT '' COMMENT '占用本会话的 worker(防多端拉同账号)',
  `expires_at` TIMESTAMP NOT NULL,
  `note` VARCHAR(500) NOT NULL DEFAULT '',
  `created_by` BIGINT UNSIGNED NOT NULL DEFAULT 0,
  `created_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  `updated_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
  PRIMARY KEY (`id`),
  KEY `idx_tenant_status` (`tenant_id`, `status`),
  KEY `idx_expires` (`expires_at`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci COMMENT='扫码登录的临时会话';
