-- ============================================================================
-- 0090 · 每租户展示序号 seq_no(全部业务资源)
--
-- 背景:所有业务表的主键 id 是全局自增,企业在列表里看到的是 10001/10023…(跨企业共用),
--   而非「本企业第 1/2/3 条」。本迁移给业务表加一个【每租户独立递增】的展示序号 seq_no,
--   前端列表展示 seq_no(企业看到 1/2/3…),业务逻辑 / 外键 / API / 路由仍用全局 id 不变。
--
-- 方案(安全版,不动主键):
--   1) 新增计数器表 tenant_seq_counters(tenant_id, entity)→seq,单行原子自增。
--   2) 各业务表加 seq_no 列 + 非唯一索引 idx_tenant_seq(tenant_id, seq_no)。
--      ⚠ 用【非唯一】索引而非唯一键:正常写入由应用层 GORM BeforeCreate 钩子经
--        tenant_seq_counters 原子分配(并发安全、不重号);但 node 数据迁移工具会批量
--        复制行,若用唯一键且复制路径未带 seq_no 会撞键。展示序号是装饰性字段,
--        宁可容忍极端情况下重号也不让插入硬失败。
--   3) 回填存量:按 (tenant_id, id) 顺序为每租户赋 1..N;计数器置为各租户当前 MAX。
--
-- 序号分配的应用层逻辑见 internal/pkg/seqno + 各 model 的 BeforeCreate 钩子。
-- ============================================================================

-- ─── 1. 计数器表(每租户每实体一行,seq 单调递增) ───────────────────────────────
CREATE TABLE `tenant_seq_counters` (
  `tenant_id` BIGINT UNSIGNED NOT NULL,
  `entity` VARCHAR(40) NOT NULL COMMENT '实体名=业务表名,如 articles',
  `seq` BIGINT UNSIGNED NOT NULL DEFAULT 0 COMMENT '该租户该实体已分配到的最大序号',
  `updated_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
  PRIMARY KEY (`tenant_id`, `entity`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci COMMENT='每租户展示序号计数器';

-- ─── 2. 各业务表加 seq_no 列 + 非唯一索引 ──────────────────────────────────────
ALTER TABLE `articles`              ADD COLUMN `seq_no` BIGINT UNSIGNED NOT NULL DEFAULT 0 COMMENT '每租户展示序号(装饰用,业务仍用 id)' AFTER `id`, ADD KEY `idx_tenant_seq` (`tenant_id`, `seq_no`);
ALTER TABLE `batch_tasks`           ADD COLUMN `seq_no` BIGINT UNSIGNED NOT NULL DEFAULT 0 COMMENT '每租户展示序号(装饰用,业务仍用 id)' AFTER `id`, ADD KEY `idx_tenant_seq` (`tenant_id`, `seq_no`);
ALTER TABLE `keyword_groups`        ADD COLUMN `seq_no` BIGINT UNSIGNED NOT NULL DEFAULT 0 COMMENT '每租户展示序号(装饰用,业务仍用 id)' AFTER `id`, ADD KEY `idx_tenant_seq` (`tenant_id`, `seq_no`);
ALTER TABLE `keyword_targets`       ADD COLUMN `seq_no` BIGINT UNSIGNED NOT NULL DEFAULT 0 COMMENT '每租户展示序号(装饰用,业务仍用 id)' AFTER `id`, ADD KEY `idx_tenant_seq` (`tenant_id`, `seq_no`);
ALTER TABLE `knowledge_items`       ADD COLUMN `seq_no` BIGINT UNSIGNED NOT NULL DEFAULT 0 COMMENT '每租户展示序号(装饰用,业务仍用 id)' AFTER `id`, ADD KEY `idx_tenant_seq` (`tenant_id`, `seq_no`);
ALTER TABLE `prompt_templates`      ADD COLUMN `seq_no` BIGINT UNSIGNED NOT NULL DEFAULT 0 COMMENT '每租户展示序号(装饰用,业务仍用 id)' AFTER `id`, ADD KEY `idx_tenant_seq` (`tenant_id`, `seq_no`);
ALTER TABLE `automation_templates`  ADD COLUMN `seq_no` BIGINT UNSIGNED NOT NULL DEFAULT 0 COMMENT '每租户展示序号(装饰用,业务仍用 id)' AFTER `id`, ADD KEY `idx_tenant_seq` (`tenant_id`, `seq_no`);
ALTER TABLE `conversion_goals`      ADD COLUMN `seq_no` BIGINT UNSIGNED NOT NULL DEFAULT 0 COMMENT '每租户展示序号(装饰用,业务仍用 id)' AFTER `id`, ADD KEY `idx_tenant_seq` (`tenant_id`, `seq_no`);
ALTER TABLE `metric_tasks`          ADD COLUMN `seq_no` BIGINT UNSIGNED NOT NULL DEFAULT 0 COMMENT '每租户展示序号(装饰用,业务仍用 id)' AFTER `id`, ADD KEY `idx_tenant_seq` (`tenant_id`, `seq_no`);
ALTER TABLE `leads`                 ADD COLUMN `seq_no` BIGINT UNSIGNED NOT NULL DEFAULT 0 COMMENT '每租户展示序号(装饰用,业务仍用 id)' AFTER `id`, ADD KEY `idx_tenant_seq` (`tenant_id`, `seq_no`);

-- ─── 3. 回填存量数据(MySQL 5.7:UPDATE...ORDER BY + 用户变量按序累加) ──────────
-- 说明:对每张表按 (tenant_id, id) 升序逐行赋序号;@tid 记录上一行租户,租户切换则归 1。
--   该「同一语句内读写同一用户变量」写法在 5.7 配合 ORDER BY 可靠(8.0 已废弃,本库为 5.7)。
--   含软删行一并编号(保证同租户 seq_no 不与已删行碰撞)。计数器置为各租户 MAX(seq_no)。
--   ⚠ 所有回填一律带 WHERE tenant_id > 0:① 业务表本不该有 tenant_id=0 行,但脏数据/历史残留若有一条,
--     @tid:=0 为假值会让 CASE 落空返回 NULL → 写入 NOT NULL 的 seq_no 触发 1048 使整条迁移失败;
--     ② prompt_templates 的 tenant_id=0 系统模板本就不分配展示序号(留 0,前端显示「—」)。统一加 > 0 既防御又自洽。

SET @tid := NULL; SET @sq := 0;
UPDATE `articles` SET `seq_no` = (CASE WHEN @tid = `tenant_id` THEN @sq := @sq + 1 WHEN @tid := `tenant_id` THEN @sq := 1 END) WHERE `tenant_id` > 0 ORDER BY `tenant_id`, `id`;
INSERT INTO `tenant_seq_counters` (`tenant_id`, `entity`, `seq`) SELECT `tenant_id`, 'articles', MAX(`seq_no`) FROM `articles` GROUP BY `tenant_id` ON DUPLICATE KEY UPDATE `seq` = GREATEST(`seq`, VALUES(`seq`));

SET @tid := NULL; SET @sq := 0;
UPDATE `batch_tasks` SET `seq_no` = (CASE WHEN @tid = `tenant_id` THEN @sq := @sq + 1 WHEN @tid := `tenant_id` THEN @sq := 1 END) WHERE `tenant_id` > 0 ORDER BY `tenant_id`, `id`;
INSERT INTO `tenant_seq_counters` (`tenant_id`, `entity`, `seq`) SELECT `tenant_id`, 'batch_tasks', MAX(`seq_no`) FROM `batch_tasks` GROUP BY `tenant_id` ON DUPLICATE KEY UPDATE `seq` = GREATEST(`seq`, VALUES(`seq`));

SET @tid := NULL; SET @sq := 0;
UPDATE `keyword_groups` SET `seq_no` = (CASE WHEN @tid = `tenant_id` THEN @sq := @sq + 1 WHEN @tid := `tenant_id` THEN @sq := 1 END) WHERE `tenant_id` > 0 ORDER BY `tenant_id`, `id`;
INSERT INTO `tenant_seq_counters` (`tenant_id`, `entity`, `seq`) SELECT `tenant_id`, 'keyword_groups', MAX(`seq_no`) FROM `keyword_groups` GROUP BY `tenant_id` ON DUPLICATE KEY UPDATE `seq` = GREATEST(`seq`, VALUES(`seq`));

SET @tid := NULL; SET @sq := 0;
UPDATE `keyword_targets` SET `seq_no` = (CASE WHEN @tid = `tenant_id` THEN @sq := @sq + 1 WHEN @tid := `tenant_id` THEN @sq := 1 END) WHERE `tenant_id` > 0 ORDER BY `tenant_id`, `id`;
INSERT INTO `tenant_seq_counters` (`tenant_id`, `entity`, `seq`) SELECT `tenant_id`, 'keyword_targets', MAX(`seq_no`) FROM `keyword_targets` GROUP BY `tenant_id` ON DUPLICATE KEY UPDATE `seq` = GREATEST(`seq`, VALUES(`seq`));

SET @tid := NULL; SET @sq := 0;
UPDATE `knowledge_items` SET `seq_no` = (CASE WHEN @tid = `tenant_id` THEN @sq := @sq + 1 WHEN @tid := `tenant_id` THEN @sq := 1 END) WHERE `tenant_id` > 0 ORDER BY `tenant_id`, `id`;
INSERT INTO `tenant_seq_counters` (`tenant_id`, `entity`, `seq`) SELECT `tenant_id`, 'knowledge_items', MAX(`seq_no`) FROM `knowledge_items` GROUP BY `tenant_id` ON DUPLICATE KEY UPDATE `seq` = GREATEST(`seq`, VALUES(`seq`));

-- prompt_templates 含 tenant_id=0 的系统模板:它们不属于任何企业,不分配展示序号(seq_no 保持 0,前端显示「—」)。
-- 只回填 tenant_id>0 的企业模板;否则 @tid:=0 为假值会让 CASE 落空返回 NULL,在 5.7 strict 模式下违反 NOT NULL。
SET @tid := NULL; SET @sq := 0;
UPDATE `prompt_templates` SET `seq_no` = (CASE WHEN @tid = `tenant_id` THEN @sq := @sq + 1 WHEN @tid := `tenant_id` THEN @sq := 1 END) WHERE `tenant_id` > 0 ORDER BY `tenant_id`, `id`;
INSERT INTO `tenant_seq_counters` (`tenant_id`, `entity`, `seq`) SELECT `tenant_id`, 'prompt_templates', MAX(`seq_no`) FROM `prompt_templates` WHERE `tenant_id` > 0 GROUP BY `tenant_id` ON DUPLICATE KEY UPDATE `seq` = GREATEST(`seq`, VALUES(`seq`));

SET @tid := NULL; SET @sq := 0;
UPDATE `automation_templates` SET `seq_no` = (CASE WHEN @tid = `tenant_id` THEN @sq := @sq + 1 WHEN @tid := `tenant_id` THEN @sq := 1 END) WHERE `tenant_id` > 0 ORDER BY `tenant_id`, `id`;
INSERT INTO `tenant_seq_counters` (`tenant_id`, `entity`, `seq`) SELECT `tenant_id`, 'automation_templates', MAX(`seq_no`) FROM `automation_templates` GROUP BY `tenant_id` ON DUPLICATE KEY UPDATE `seq` = GREATEST(`seq`, VALUES(`seq`));

SET @tid := NULL; SET @sq := 0;
UPDATE `conversion_goals` SET `seq_no` = (CASE WHEN @tid = `tenant_id` THEN @sq := @sq + 1 WHEN @tid := `tenant_id` THEN @sq := 1 END) WHERE `tenant_id` > 0 ORDER BY `tenant_id`, `id`;
INSERT INTO `tenant_seq_counters` (`tenant_id`, `entity`, `seq`) SELECT `tenant_id`, 'conversion_goals', MAX(`seq_no`) FROM `conversion_goals` GROUP BY `tenant_id` ON DUPLICATE KEY UPDATE `seq` = GREATEST(`seq`, VALUES(`seq`));

SET @tid := NULL; SET @sq := 0;
UPDATE `metric_tasks` SET `seq_no` = (CASE WHEN @tid = `tenant_id` THEN @sq := @sq + 1 WHEN @tid := `tenant_id` THEN @sq := 1 END) WHERE `tenant_id` > 0 ORDER BY `tenant_id`, `id`;
INSERT INTO `tenant_seq_counters` (`tenant_id`, `entity`, `seq`) SELECT `tenant_id`, 'metric_tasks', MAX(`seq_no`) FROM `metric_tasks` GROUP BY `tenant_id` ON DUPLICATE KEY UPDATE `seq` = GREATEST(`seq`, VALUES(`seq`));

SET @tid := NULL; SET @sq := 0;
UPDATE `leads` SET `seq_no` = (CASE WHEN @tid = `tenant_id` THEN @sq := @sq + 1 WHEN @tid := `tenant_id` THEN @sq := 1 END) WHERE `tenant_id` > 0 ORDER BY `tenant_id`, `id`;
INSERT INTO `tenant_seq_counters` (`tenant_id`, `entity`, `seq`) SELECT `tenant_id`, 'leads', MAX(`seq_no`) FROM `leads` GROUP BY `tenant_id` ON DUPLICATE KEY UPDATE `seq` = GREATEST(`seq`, VALUES(`seq`));
