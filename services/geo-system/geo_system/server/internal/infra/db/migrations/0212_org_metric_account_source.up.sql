-- 0212 · 企业 AI 测评账号来源。
-- tenant: 仅使用企业自有登录账号（兼容既有行为）
-- platform: 使用平台 GEO 体检工作台维护的 AI 登录账号

ALTER TABLE `organizations`
  ADD COLUMN `metric_account_source` VARCHAR(16) NOT NULL DEFAULT 'tenant'
    COMMENT 'AI测评账号来源:tenant=企业自有,platform=平台托管'
    AFTER `metric_enabled`;
