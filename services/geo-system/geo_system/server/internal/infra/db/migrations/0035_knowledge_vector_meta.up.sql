-- 0035 知识库向量元数据,做维度护栏。
--
-- 当 tenant 切换 embedding provider/model 时,新模型的向量维度可能与历史
-- chromem collection 不一致。chromem-go 一旦写过一条向量,collection 维度
-- 就锁死;不一致的后续 Add/Query 会报错。
--
-- 这张表存"这个 tenant 最近一次成功 embed 时的 (provider+model+dim)",
-- knowledge.Service 在每次写向量前对比,不一致直接 fail-fast 并提示运维
-- 触发"重建该租户向量库"运维 endpoint(后续阶段实现)。
CREATE TABLE IF NOT EXISTS `knowledge_vector_meta` (
  `tenant_id`      BIGINT       NOT NULL PRIMARY KEY,
  `provider_base`  VARCHAR(200) NOT NULL DEFAULT '',
  `model`          VARCHAR(100) NOT NULL DEFAULT '',
  `dim`            INT          NOT NULL DEFAULT 0,
  `updated_at`     TIMESTAMP    NOT NULL DEFAULT CURRENT_TIMESTAMP
                                          ON UPDATE CURRENT_TIMESTAMP
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
