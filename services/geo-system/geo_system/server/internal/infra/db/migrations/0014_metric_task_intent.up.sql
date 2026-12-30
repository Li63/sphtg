-- ============================================================================
-- 0014 · metric_tasks 加业务输入字段(品牌名/产品说明/品牌描述/地域)
--                + tenant 级代理绑定支持(proxy_assignments.account_id=0)
--
-- 背景:
--   产品要求"提取意图是检测的第一步"页面包含:
--     品牌名称 / 产品说明(核心词) / 品牌描述 / 客户地域 / [可选] 网站地址
--   这些是 GenerateQuestions 的关键输入,不能放在 ExtraParams JSON 里;
--   而且不同任务可能针对不同产品线,所以放任务表而不是 tenant 表更灵活。
--
-- 同时为了支持"每个企业一个代理 IP"(跨平台共享),
-- proxy_assignments 表新增唯一索引 (tenant 级绑定的 platform_code 用 '*')。
-- 老的 (platform_code='xxx', account_id=N) 绑定仍保留,新逻辑会先查 tenant 级。
-- ============================================================================

ALTER TABLE `metric_tasks`
  ADD COLUMN `brand_name` VARCHAR(120) NOT NULL DEFAULT '' COMMENT '品牌名(可与 tenant.name 不同)' AFTER `name`,
  ADD COLUMN `brand_aliases` JSON NULL COMMENT '品牌别名候选(英文名/缩写/产品名),过滤提问词 + 检测品牌曝光都用它' AFTER `brand_name`,
  ADD COLUMN `product_description` VARCHAR(500) NOT NULL DEFAULT '' COMMENT '主营产品/服务/核心词,如 国学培训/20万SUV' AFTER `brand_aliases`,
  ADD COLUMN `brand_description` TEXT NULL COMMENT '品牌简介,≥20 字' AFTER `product_description`,
  ADD COLUMN `region` VARCHAR(80) NOT NULL DEFAULT '' COMMENT '客户地域,如 杭州/全国;非空时用作提问词前缀' AFTER `brand_description`,
  ADD COLUMN `source_url` VARCHAR(500) NOT NULL DEFAULT '' COMMENT '基于网站地址提取意图时的源 URL(可选)' AFTER `region`;

-- 把 proxy_assignments.account_id 改为允许 0;account_id=0 + platform_code='*'
-- 表示"租户级代理"(同 tenant 所有平台共享同一代理 IP)。
-- 这里不加字段,只是用约定:
--   platform_code='*'  + account_id=tenant_id  → 租户级代理
--   platform_code='xx' + account_id=account_id → 账号级代理(老语义保留兼容)
--
-- 新增一个唯一索引 (platform_code, account_id),用 ON DUPLICATE KEY 走 upsert。
-- 注意:proxy_assignments 表已存在,如已有相同组合的脏数据这条 migration 会报错——
-- 先 dedupe 后再加索引,保证幂等。
DELETE pa1 FROM `proxy_assignments` pa1
  INNER JOIN `proxy_assignments` pa2
  ON pa1.platform_code = pa2.platform_code
  AND pa1.account_id = pa2.account_id
  AND pa1.id < pa2.id;

ALTER TABLE `proxy_assignments`
  ADD UNIQUE KEY `uk_platform_account` (`platform_code`, `account_id`);
