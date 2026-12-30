-- 0178 · 自动任务运行实体 + 渠道发布意图 + 节点退款 outbox
-- ① automation_runs:每次执行(cron/手动)一行。(template_id, scheduled_slot) 唯一 =
--    同一计划槽只被认领一次,根治 cron 重入 / 多实例双跑 / 双计费;失败留痕可见、可审计。
CREATE TABLE `automation_runs` (
  `id`             BIGINT NOT NULL AUTO_INCREMENT,
  `template_id`    BIGINT NOT NULL,
  `tenant_id`      BIGINT NOT NULL,
  `trigger_kind`   VARCHAR(16) NOT NULL DEFAULT 'cron' COMMENT 'cron|manual',
  `scheduled_slot` VARCHAR(48) NOT NULL COMMENT 'cron=北京时间分钟槽 yyyymmddHHMM;manual=幂等键',
  `run_seq`        BIGINT NOT NULL DEFAULT 0 COMMENT '认领时模板 run_seq 快照,驱动轮换',
  `status`         VARCHAR(16) NOT NULL DEFAULT 'running' COMMENT 'running|succeeded|failed',
  `stage`          VARCHAR(32) NOT NULL DEFAULT 'claimed' COMMENT 'claimed|generating|billing|approving|dispatching|done',
  `bill_ref_id`    BIGINT NOT NULL DEFAULT 0 COMMENT '本轮生成会话稳定计费ref(段i=ref+i)',
  `article_id`     BIGINT NOT NULL DEFAULT 0,
  `error_code`     VARCHAR(64) NOT NULL DEFAULT '',
  `error_message`  VARCHAR(1000) NOT NULL DEFAULT '',
  `started_at`     TIMESTAMP NULL DEFAULT NULL,
  `finished_at`    TIMESTAMP NULL DEFAULT NULL,
  `created_at`     TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  `updated_at`     TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
  PRIMARY KEY (`id`),
  UNIQUE KEY `uk_runs_tpl_slot` (`template_id`, `scheduled_slot`),
  KEY `idx_runs_tpl` (`template_id`, `id`),
  KEY `idx_runs_tenant` (`tenant_id`, `id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci COMMENT='自动任务运行记录';

-- ② 模板补运行游标与可见性列:run_seq 每次认领 +1(词/矩阵/提示词/转化目标轮换的持久游标,
--    根治 last_run_at 分钟取模在整除间隔下卡死);last_error/last_attempt_at 让「跑了但失败」不再不可见。
ALTER TABLE `automation_templates`
  ADD COLUMN `run_seq` BIGINT NOT NULL DEFAULT 0 COMMENT '运行序号,认领时递增,驱动轮换' AFTER `media_rotate_cursor`,
  ADD COLUMN `last_attempt_at` TIMESTAMP NULL DEFAULT NULL COMMENT '最近一次认领执行时间(无论成败)' AFTER `last_run_at`,
  ADD COLUMN `last_success_at` TIMESTAMP NULL DEFAULT NULL AFTER `last_attempt_at`,
  ADD COLUMN `last_error` VARCHAR(500) NOT NULL DEFAULT '' AFTER `last_success_at`;

-- 存量模板 run_seq 从 0 起即可(轮换从头开始,无破坏)。

-- ③ 渠道发布意图:文章落库后原子写入,worker 认领执行+退避重试。
--    根治「Dispatch/Place 调用本身失败(DB 抖动/超时/配图未就绪)只记日志 → 永久漏发」。
CREATE TABLE `automation_publish_intents` (
  `id`            BIGINT NOT NULL AUTO_INCREMENT,
  `tenant_id`     BIGINT NOT NULL,
  `template_id`   BIGINT NOT NULL,
  `run_id`        BIGINT NOT NULL DEFAULT 0,
  `article_id`    BIGINT NOT NULL,
  `channel`       VARCHAR(20) NOT NULL COMMENT 'media_square|selfmedia|custom_sites',
  `payload`       JSON NULL COMMENT '渠道配置快照(模板对应 JSON 列)',
  `status`        VARCHAR(16) NOT NULL DEFAULT 'pending' COMMENT 'pending|done|skipped|failed',
  `attempts`      INT NOT NULL DEFAULT 0,
  `next_retry_at` TIMESTAMP NULL DEFAULT NULL,
  `last_error`    VARCHAR(500) NOT NULL DEFAULT '',
  `created_at`    TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  `updated_at`    TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
  PRIMARY KEY (`id`),
  UNIQUE KEY `uk_intents_article_channel` (`article_id`, `channel`),
  KEY `idx_intents_claim` (`status`, `next_retry_at`, `id`),
  KEY `idx_intents_tpl` (`template_id`, `id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci COMMENT='自动任务渠道发布意图';

-- ④ 节点退款 outbox:fed 退款(serve-time 预扣冲销/中心批发冲销)失败时落盘,
--    后台按退避重试直至成功,根治「退款失败仅记日志 → 代理被永久少退」。
--    (action, ref_id) 唯一:同一笔退款只挂一条,重复入队幂等。
CREATE TABLE `pricing_refund_outbox` (
  `id`            BIGINT NOT NULL AUTO_INCREMENT,
  `action`        VARCHAR(64) NOT NULL COMMENT 'fed.Refund 的 kind/action 桶',
  `ref_id`        BIGINT NOT NULL,
  `attempts`      INT NOT NULL DEFAULT 0,
  `next_retry_at` TIMESTAMP NULL DEFAULT NULL,
  `last_error`    VARCHAR(500) NOT NULL DEFAULT '',
  `done`          TINYINT(1) NOT NULL DEFAULT 0,
  `created_at`    TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  `updated_at`    TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
  PRIMARY KEY (`id`),
  UNIQUE KEY `uk_refund_outbox_ref` (`action`, `ref_id`),
  KEY `idx_refund_outbox_claim` (`done`, `next_retry_at`, `id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci COMMENT='节点退款重试 outbox';
