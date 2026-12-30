-- ============================================================================
-- 0122 · media_item_embeddings:图库图片的语义向量(R8 智能选图升级)。
--
-- 背景:0117 起「图库选图」已是「按标注智能选 + 随机回落」,但匹配靠关键词 LIKE 重叠,
-- 同义/改写词必失配(标题「智慧工厂」配不上描述「自动化车间」)。本表给已标注图片存一份
-- 语义向量(由标注 description+tags 经 embedding 服务算出),选图时按余弦相似度取最贴近文章主题的图,
-- 不足/无向量时回落原关键词匹配、再回落随机。复用 knowledge 同款 embedding 基建(bge-small-zh)。
--
-- 单独建表(不往 media_items 加大字段):避免图库列表/随机选图等热路径每次加载 MEDIUMBLOB。
-- embed_sig = 算这条向量时用的「来源|模型」签名;换 embedding 源后旧向量签名不匹配则跳过(防跨模型余弦失真)。
-- ============================================================================
CREATE TABLE IF NOT EXISTS `media_item_embeddings` (
  `media_item_id` BIGINT NOT NULL COMMENT '对应 media_items.id',
  `tenant_id`     BIGINT NOT NULL COMMENT '租户隔离',
  `embed_sig`     VARCHAR(160) NOT NULL DEFAULT '' COMMENT 'embedding 来源签名(来源|模型),换源后旧向量失效',
  `embedding`     MEDIUMBLOB NOT NULL COMMENT 'float32 向量,小端 4 字节/维',
  `updated_at`    DATETIME NOT NULL,
  PRIMARY KEY (`media_item_id`),
  KEY `idx_mie_tenant` (`tenant_id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COMMENT='图库图片语义向量(智能选图)';
