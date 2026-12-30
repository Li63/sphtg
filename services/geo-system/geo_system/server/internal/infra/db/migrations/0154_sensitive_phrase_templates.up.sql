-- ============================================================================
-- 0154 · 敏感话术模板(备语料)。
--
-- 企业维护若干套"生成文章时禁止出现的词/短语"(如医疗行业禁提"手术室 / X光")。
-- 单篇/批量/自动任务生成时可多选启用:选中模板词表合并去重后注入生成请求 —
-- prompt 负向硬约束(【敏感话术硬约束】)+ 出口 ScrubSensitivePhrases 确定性删除双保险。
--
-- phrases 为 JSON 数组串(如 ["手术室","X光"]),用 TEXT 而非 JSON 列型(兼容 MySQL 5.6);
-- 读写经 Go 侧 normalize 收口。seq_no 为每租户展示序号(pkg/seqno,迁移 0090 体系)。
-- ============================================================================

CREATE TABLE IF NOT EXISTS `sensitive_phrase_templates` (
  `id`          BIGINT       NOT NULL AUTO_INCREMENT,
  `seq_no`      BIGINT       NOT NULL DEFAULT 0 COMMENT '每租户展示序号(装饰用,业务仍用 id)',
  `tenant_id`   BIGINT       NOT NULL COMMENT '企业 organizations.id',
  `name`        VARCHAR(120) NOT NULL COMMENT '模板名称(租户内唯一,软删除后可复用)',
  `description` VARCHAR(500) NOT NULL DEFAULT '' COMMENT '用途说明(如:医疗行业广告法禁词)',
  `phrases`     TEXT         NOT NULL COMMENT '禁用词 JSON 数组串,单套上限 500 条',
  `enabled`     TINYINT(1)   NOT NULL DEFAULT 1 COMMENT '1=启用 0=停用(生成表单不展示,存量引用跳过)',
  `created_by`  BIGINT       NOT NULL DEFAULT 0,
  `created_at`  DATETIME     NOT NULL,
  `updated_at`  DATETIME     NOT NULL,
  `deleted_at`  DATETIME     NULL,
  PRIMARY KEY (`id`),
  KEY `idx_spt_tenant` (`tenant_id`),
  KEY `idx_spt_deleted` (`deleted_at`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COMMENT='敏感话术模板(生成文章禁用词,备语料)';
