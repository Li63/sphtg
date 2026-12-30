-- ============================================================================
-- 0163 · 文章规则模板 · 企业自定义分类。
--
-- 0155 的五阶段分类(seed/compare/trust/convert/moat)保持为产品内置默认;本迁移在其
-- 之外允许企业自建分类(CRUD)。模板经 "c<id>" 形式的 key 引用自定义分类(存于
-- article_rule_templates.category,VARCHAR(20) 足够)——按 id 引用,改名不破引用;
-- 删除分类须先清空/移走其下模板(服务端拦截)。
-- ============================================================================
CREATE TABLE IF NOT EXISTS `article_rule_categories` (
  `id`         BIGINT      NOT NULL AUTO_INCREMENT,
  `seq_no`     BIGINT      NOT NULL DEFAULT 0 COMMENT '每租户展示序号(装饰用,业务仍用 id)',
  `tenant_id`  BIGINT      NOT NULL COMMENT '归属企业',
  `name`       VARCHAR(40) NOT NULL COMMENT '分类名(租户内唯一,且不得与内置五类重名)',
  `created_by` BIGINT      NOT NULL DEFAULT 0,
  `created_at` DATETIME    NOT NULL,
  `updated_at` DATETIME    NOT NULL,
  `deleted_at` DATETIME    NULL,
  PRIMARY KEY (`id`),
  KEY `idx_arc_tenant` (`tenant_id`),
  KEY `idx_arc_deleted` (`deleted_at`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COMMENT='文章规则模板·企业自定义分类(内置五阶段之外,迁移0163)';
