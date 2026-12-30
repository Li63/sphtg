-- ============================================================================
-- 0008 · 给 organizations 加 storefront_enabled 字段
--
-- 控制每家企业是否开通"05 立门面"(企业 AI 官网 + AI 客服 + 留资 + 自定义域名)。
-- 由超管在 admin OrgsView 切换。
--
-- 默认 1(开启) — 保守路线选 0 也行,但既然代码默认走 enabled,这里保持 1
-- 让现有客户无感升级;超管可按需为某家关停。
-- ============================================================================

ALTER TABLE `organizations`
  ADD COLUMN `storefront_enabled` TINYINT(1) NOT NULL DEFAULT 1
    COMMENT '是否开通企业 AI 官网功能;0=关闭 1=开启'
    AFTER `business_hours`;
