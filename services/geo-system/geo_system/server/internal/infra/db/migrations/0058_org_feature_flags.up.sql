-- ============================================================================
-- 0058 · organizations 功能开关与审核策略
--
-- 配合三项需求:
--   1) 企业 AI 官网(storefront)默认不开启:把列默认从 1 改为 0(仅影响"新建企业",
--      存量企业保留各自现值,不被动关停)。
--   2) AI 测评(metric)新增 per-企业开关 metric_enabled,默认 1(开启)。
--   3) 文章发布(媒体广场投放)/ 自动任务 各自的"是否需要审核"开关,默认 1(需审核),
--      与现状(投放/模板均强制审核)保持一致。
--
-- 另:本次给"对外发布 / 媒体广场投放"新增了"企业认证未通过即拦截"的门禁。
-- 若不兜底,存量企业(当前多为 unverified)会被新门禁全部误锁,故这里把存量企业
-- 的 cert_status 从 unverified/pending 统一刷成 verified;rejected 保持原值(继续受限)。
-- 新建企业仍默认 unverified,需走认证审核。
-- ============================================================================

ALTER TABLE `organizations`
  ADD COLUMN `metric_enabled` TINYINT(1) NOT NULL DEFAULT 1
    COMMENT '是否启用AI测评;0=关闭 1=开启' AFTER `storefront_enabled`,
  ADD COLUMN `article_review_required` TINYINT(1) NOT NULL DEFAULT 1
    COMMENT '文章发布(媒体广场投放)是否需平台审核;0=免审 1=需审核' AFTER `metric_enabled`,
  ADD COLUMN `automation_review_required` TINYINT(1) NOT NULL DEFAULT 1
    COMMENT '自动任务模板是否需平台审核;0=免审 1=需审核' AFTER `article_review_required`;

-- 新建企业默认不开通 AI 官网(SET DEFAULT 只改 DDL 默认,不回写存量行)。
ALTER TABLE `organizations` ALTER COLUMN `storefront_enabled` SET DEFAULT 0;

-- 存量企业认证状态兜底:避免新增 cert 门禁后误锁老客户。
UPDATE `organizations`
   SET `cert_status` = 'verified'
 WHERE `cert_status` IN ('unverified', 'pending');
