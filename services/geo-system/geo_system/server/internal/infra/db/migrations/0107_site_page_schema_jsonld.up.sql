-- ============================================================================
-- 0107 · 企业 AI 官网页面结构化数据(schema.org JSON-LD)
--
-- 背景:GEO(生成式引擎优化)产品需要让 AI 引擎更好地"理解+推荐"企业站点。
--   schema.org 结构化数据(JSON-LD)写进页面 <head>,是被搜索/AI 引擎广泛识别的语义信号。
--
--   pages 加一列 schema_jsonld(JSON,可空):
--     - 用户可在页面 SEO 面板手写 schema.org JSON-LD;
--     - 也可点「AI 生成」基于企业资料/知识库一键生成后落入此列。
--   渲染时(render/site engine)若该列非空,注入 <script type="application/ld+json">。
--
--   既有页面该列为 NULL,渲染端按"无结构化数据"处理,行为零回归,无需数据回填。
-- ============================================================================

ALTER TABLE `pages`
  ADD COLUMN `schema_jsonld` JSON NULL
    COMMENT 'schema.org 结构化数据(JSON-LD);手写或 AI 生成;非空时注入页面 <head>' AFTER `og_image_url`;
