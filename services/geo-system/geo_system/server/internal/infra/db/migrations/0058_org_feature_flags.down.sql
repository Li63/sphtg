-- 回滚 0058。
-- 注:cert_status 的兜底刷值不可逆(无法区分"原本就是 verified"与"被本迁移刷成 verified"),
-- 因此 down 不回滚 cert_status,仅还原列与默认值。
ALTER TABLE `organizations` ALTER COLUMN `storefront_enabled` SET DEFAULT 1;

ALTER TABLE `organizations`
  DROP COLUMN `automation_review_required`,
  DROP COLUMN `article_review_required`,
  DROP COLUMN `metric_enabled`;
