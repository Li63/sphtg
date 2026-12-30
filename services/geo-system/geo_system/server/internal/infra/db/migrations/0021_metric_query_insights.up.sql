-- 0021_metric_query_insights:per-query 单点分析结果。
--
-- 设计动机:原 analyzer 把整个 task 的所有 query response 塞进一次 LLM 调用
-- 生成报告,带来两个问题:
--  1. response_text 累计长度逼近 max_tokens,LLM 输出经常被截断,JSON 解析失败
--  2. 用户无法看到单 query 的分析视角(每个询问命中了什么维度/品牌/竞品)
--
-- 拆成 per-query 后:每次 Ask 完成就跑一次轻量 LLM 分析,落到本表;Build 改为
-- 聚合本表的预计算结果(不再让 LLM 通读全部 response),稳定性和细粒度都改善。
--
-- 字段拆分:结构化字段(brand_mentioned/sentiment/...)放外层便于 SQL 聚合,
-- JSON 字段(dimension_hits/competitors_mentioned/...)放灵活内容供前端渲染。

CREATE TABLE IF NOT EXISTS `metric_query_insights` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `query_id` BIGINT UNSIGNED NOT NULL COMMENT '关联 metric_queries.id;1:1',
  `task_id` BIGINT UNSIGNED NOT NULL COMMENT '冗余便于按任务聚合',
  `tenant_id` BIGINT UNSIGNED NOT NULL COMMENT '冗余便于按租户隔离',

  -- 结构化字段(便于 SQL 聚合 + 雷达图/可见度桶直接读)
  `brand_mentioned` TINYINT(1) NOT NULL DEFAULT 0 COMMENT '答复中是否提到本品牌',
  `brand_sentiment` VARCHAR(16) NOT NULL DEFAULT '' COMMENT 'positive/neutral/negative',
  `brand_position_rank` INT NOT NULL DEFAULT -1 COMMENT '本品牌在所有提及品牌里排第几(1-based);-1=未提及',
  `recommendation_strength` VARCHAR(16) NOT NULL DEFAULT 'none' COMMENT 'strong/weak/none/negative',
  `answer_completeness` VARCHAR(16) NOT NULL DEFAULT 'partial' COMMENT 'full/partial/off_topic — off_topic 在聚合时应被过滤',
  `answer_stage` VARCHAR(16) NOT NULL DEFAULT '' COMMENT 'evaluation/questioning/decision — LLM 判定实际偏向阶段',

  -- 灵活 JSON 字段
  `dimension_hits` JSON NULL COMMENT '[{dimension, score, evidence}] 该 query 命中的维度评分',
  `competitors_mentioned` JSON NULL COMMENT '[{name, sentiment, position_rank, first_offset, advantages:[...]}] 竞品提及列表',
  `evidence_quotes` JSON NULL COMMENT '["原文片段..."] 3-5 句证据引用,供 portal 详情页展示',
  `citation_sources` JSON NULL COMMENT '["百度百科","知乎"] AI 引用的信息源,GEO 投放方向',
  `content_gaps` JSON NULL COMMENT '["缺少售后对比",...] AI 答复里的信息缺口,改进建议来源',
  `brand_attributes` JSON NULL COMMENT '["专业","本地化"] AI 给本品牌打的属性标签,心智画像',

  -- 元数据
  `llm_model` VARCHAR(64) NOT NULL DEFAULT '' COMMENT '调用的 LLM 模型名',
  `tokens_used` INT NOT NULL DEFAULT 0,
  `duration_ms` INT NOT NULL DEFAULT 0 COMMENT 'LLM 调用耗时',
  `error` VARCHAR(500) NOT NULL DEFAULT '' COMMENT 'LLM 调用或解析报错;非空表示本条 insight 失败',

  `created_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  `updated_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,

  PRIMARY KEY (`id`),
  UNIQUE KEY `uq_query` (`query_id`) COMMENT '1 query 只能有 1 条 insight,重跑 upsert',
  KEY `idx_task_brand` (`task_id`, `brand_mentioned`),
  KEY `idx_tenant_created` (`tenant_id`, `created_at`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci
  COMMENT='per-query LLM 单点分析结果,analyzer 聚合的原子数据源';
