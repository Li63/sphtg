-- ============================================================================
-- 0155 · 文章规则模板(备语料,内容五阶体系)。
--
-- 把一次文章生成要挨个选的全部参数(关键词矩阵/提示词模板/知识库引用/联系方式/摘要/字数/
-- 配图来源/标题三开关/敏感话术模板/发布配置 等)打包成可复用预设;单篇/批量/自动任务表单
-- 选中模板一键回填。分类为产品定死的五阶段(对应用户从起念到成交):
--   seed=认知种草(种草层) compare=竞品对标(对比层) trust=信任背书(质疑层)
--   convert=临门转化(决策层) moat=口碑护城(长期信任层)
--
-- params 为「表单字段→值」JSON 对象串,后端视为不透明配置(仅限制 64KB 与必须为对象),
-- 由三个生成表单按各自支持的字段挑选回填 —— 新增生成参数零迁移。TEXT 兼容 MySQL 5.6。
-- ============================================================================

CREATE TABLE IF NOT EXISTS `article_rule_templates` (
  `id`          BIGINT       NOT NULL AUTO_INCREMENT,
  `seq_no`      BIGINT       NOT NULL DEFAULT 0 COMMENT '每租户展示序号(装饰用,业务仍用 id)',
  `tenant_id`   BIGINT       NOT NULL COMMENT '企业 organizations.id',
  `name`        VARCHAR(120) NOT NULL COMMENT '模板名称(租户内唯一,软删除后可复用)',
  `category`    VARCHAR(20)  NOT NULL DEFAULT 'seed' COMMENT '五阶段分类:seed/compare/trust/convert/moat',
  `description` VARCHAR(500) NOT NULL DEFAULT '' COMMENT '模板说明(这套参数适合写什么)',
  `params`      TEXT         NOT NULL COMMENT '生成参数包 JSON 对象串(表单字段→值,64KB 上限)',
  `enabled`     TINYINT(1)   NOT NULL DEFAULT 1 COMMENT '1=启用 0=停用(生成表单选择器不展示)',
  `created_by`  BIGINT       NOT NULL DEFAULT 0,
  `created_at`  DATETIME     NOT NULL,
  `updated_at`  DATETIME     NOT NULL,
  `deleted_at`  DATETIME     NULL,
  PRIMARY KEY (`id`),
  KEY `idx_art_tenant` (`tenant_id`),
  KEY `idx_art_deleted` (`deleted_at`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COMMENT='文章规则模板(生成参数一键预设,五阶段分类)';
