-- ============================================================================
-- 0157 · 知识库「问卷问答」(备语料)。
--
-- 客户轻松答、运营补全、AI 拼装成知识库内容:
--   问卷 = 必答区(固定 15 题快照,覆盖 企业介绍/产品服务/联系方式/客户案例/企业背书/服务承诺/
--   推荐理由/常见问题 8 板块)+ 选答区(AI 按客户行业动态出题)。答不上来的硬事实标【待补】,
--   由运营(超管/代理「代入企业」)查证补齐。提交后 AI 按板块拼装知识草稿(缺内容板块按行业
--   默认内容兜底并标注),预览确认后正式入库 knowledge_items(source_type='questionnaire',
--   按板块自动建知识分类),进入现有语料供文章生成引用。
--
-- 规则:① 必答未全部处理(作答或标待补)不能提交;② 每板块必有内容(缺的兜底并提示);
--       ③ 选答题随行业变,一个行业一套(knowledge_qnr_industry_sets 平台级缓存)。
--
-- 快照/答案/草稿以 JSON 串存 TEXT/MEDIUMTEXT(结构强演进,不建窄表;读写经 Go 侧收口)。
-- ============================================================================

CREATE TABLE IF NOT EXISTS `knowledge_questionnaires` (
  `id`                 BIGINT       NOT NULL AUTO_INCREMENT,
  `seq_no`             BIGINT       NOT NULL DEFAULT 0 COMMENT '每租户展示序号(装饰用,业务仍用 id)',
  `tenant_id`          BIGINT       NOT NULL COMMENT '企业 organizations.id',
  `status`             VARCHAR(20)  NOT NULL DEFAULT 'draft' COMMENT 'draft=填写中 submitted=必答交齐 assembled=已拼装待确认 confirmed=已入库',
  `industry`           VARCHAR(120) NOT NULL DEFAULT '' COMMENT '客户行业(创建时取企业资料快照,可修正;选答区按它出题)',
  `required_questions` TEXT         NOT NULL COMMENT '必答区题目快照 JSON 数组(创建时固化,改题不影响进行中的问卷)',
  `optional_questions` TEXT         NOT NULL COMMENT '选答区题目 JSON 数组(AI 按行业出题)',
  `answers`            MEDIUMTEXT   NOT NULL COMMENT '答案 JSON 对象:题key → {answer, pending(待补)}',
  `drafts`             MEDIUMTEXT   NOT NULL COMMENT '板块知识草稿 JSON 数组:{board,title,content,fallback,knowledge_id}',
  `submitted_at`       DATETIME     NULL,
  `confirmed_at`       DATETIME     NULL,
  `created_by`         BIGINT       NOT NULL DEFAULT 0,
  `created_at`         DATETIME     NOT NULL,
  `updated_at`         DATETIME     NOT NULL,
  `deleted_at`         DATETIME     NULL,
  PRIMARY KEY (`id`),
  KEY `idx_kq_tenant` (`tenant_id`),
  KEY `idx_kq_deleted` (`deleted_at`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COMMENT='知识库问卷问答(客户答→运营补→AI拼装入库)';

CREATE TABLE IF NOT EXISTS `knowledge_qnr_industry_sets` (
  `id`         BIGINT       NOT NULL AUTO_INCREMENT,
  `industry`   VARCHAR(120) NOT NULL COMMENT '行业名(客户填写的原文,平台级共享缓存)',
  `questions`  TEXT         NOT NULL COMMENT '该行业的选答题 JSON 数组(AI 出题一次,后续复用)',
  `created_at` DATETIME     NOT NULL,
  `updated_at` DATETIME     NOT NULL,
  PRIMARY KEY (`id`),
  UNIQUE KEY `uk_qnr_industry` (`industry`(120))
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COMMENT='问卷选答题行业模板缓存(一个行业一套)';
