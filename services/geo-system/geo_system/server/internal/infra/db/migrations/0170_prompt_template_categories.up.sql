-- ============================================================================
-- 0170 · 提示词模板 · 分类字典(三作用域)+ 分类 CRUD。
--
-- 与 0163(文章规则模板分类)的关键差异:提示词模板会【跨作用域搬运】——联邦下发节点
-- (Export/Import)、企业从模板中心拉副本(CopyToTenant)、代理拉副本(CopyToAgent),
-- "c<id>" 式引用在目标库的 id 空间里必然断裂。故 prompt_templates.category 直存
-- 分类【名称】明文:名称随行携带,搬到哪都能正确分组;改名由服务层在同作用域内
-- 级联 UPDATE 模板(见 prompt.Service.RenameCategory)。
--
-- 作用域 = (tenant_id, owner_agent_id),对齐 prompt_templates 的归属模型:
--   平台(超管/节点超管)  tenant_id=0  且 owner_agent_id=0
--   中心代理自建          tenant_id=0  且 owner_agent_id=代理orgs.id
--   企业私有              tenant_id>0  且 owner_agent_id=0
-- ============================================================================
CREATE TABLE IF NOT EXISTS `prompt_template_categories` (
  `id`             BIGINT      NOT NULL AUTO_INCREMENT,
  `seq_no`         BIGINT      NOT NULL DEFAULT 0 COMMENT '每归属组织展示序号(装饰用,业务仍用 id)',
  `tenant_id`      BIGINT      NOT NULL DEFAULT 0 COMMENT '企业作用域(>0);平台/代理作用域恒 0',
  `owner_agent_id` BIGINT      NOT NULL DEFAULT 0 COMMENT '中心代理作用域(>0,值=代理 orgs.id);平台/企业作用域恒 0',
  `name`           VARCHAR(40) NOT NULL COMMENT '分类名(作用域内唯一;模板 category 列直存该名称)',
  `created_by`     BIGINT      NOT NULL DEFAULT 0,
  `created_at`     DATETIME    NOT NULL,
  `updated_at`     DATETIME    NOT NULL,
  `deleted_at`     DATETIME    NULL,
  PRIMARY KEY (`id`),
  KEY `idx_ptc_scope` (`tenant_id`, `owner_agent_id`),
  KEY `idx_ptc_deleted` (`deleted_at`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COMMENT='提示词模板·分类字典(按作用域隔离,迁移0170)';

-- 历史清洗:category='article' 是旧 AI 生成入口的硬编码占位值(全库同值,无区分语义),
-- 归一为空串=未分类,避免上线后所有模板挤在一个无意义的 "article" 分组里。
UPDATE `prompt_templates` SET `category` = '' WHERE `category` = 'article';
