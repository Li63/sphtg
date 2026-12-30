-- 0036 知识库召回评测集。
--
-- 用途:运营在 portal 录入"应当被命中的金标问答对":
--   question         访客可能问的话
--   expected_items   JSON 数组 [item_id1, item_id2, ...]
-- 然后一键跑当前 RAG 配置,后端按 expected_items 计算 recall@k / MRR@k,
-- 返回每条命中明细。每改一次 chunker / topK / threshold 都可以重跑这套对照。
CREATE TABLE IF NOT EXISTS `knowledge_eval_cases` (
  `id`             BIGINT       NOT NULL AUTO_INCREMENT PRIMARY KEY,
  `tenant_id`      BIGINT       NOT NULL,
  `question`       VARCHAR(500) NOT NULL,
  `expected_items` JSON         NOT NULL,
  `note`           VARCHAR(300) NOT NULL DEFAULT '',
  `created_by`     BIGINT       NOT NULL DEFAULT 0,
  `created_at`     TIMESTAMP    NOT NULL DEFAULT CURRENT_TIMESTAMP,
  `updated_at`     TIMESTAMP    NOT NULL DEFAULT CURRENT_TIMESTAMP
                                          ON UPDATE CURRENT_TIMESTAMP,
  KEY `idx_tenant` (`tenant_id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
