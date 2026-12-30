-- ============================================================================
-- 0089 · 关键词矩阵描述字段扩容 VARCHAR(500) → TEXT
--
-- 起因:新建 / AI 生成矩阵时,描述里常被塞入整段业务线索 / 企业简介,
--   超出 VARCHAR(500) 触发 MySQL Error 1406 (Data too long),原始报错直接弹到前端。
--   描述本就是「对内说明」性质的备注,不该卡 500 字 → 放宽为 TEXT(上限 64KB,足够)。
--
-- 配套:后端新增 errcode 友好错误翻译(1406/1062 等)、前端表单 show-count,
--   形成多层防线;本迁移负责消除该字段的硬上限这一根因。
-- ============================================================================

-- 仍保持 NOT NULL(TEXT 不能带 DEFAULT,但可 NOT NULL):与原列(VARCHAR(500) NOT NULL)及 GORM 非指针 string 一致,
-- 避免 NULL 落库时被扫进 Go string 报错。写入方一律写 TrimSpace 结果(空即 ''),既有数据非空,MODIFY 不产生 NULL。
ALTER TABLE `keyword_groups`
  MODIFY COLUMN `description` TEXT NOT NULL COMMENT '矩阵对内说明(放宽为 TEXT,原 VARCHAR(500) 易溢出)';
