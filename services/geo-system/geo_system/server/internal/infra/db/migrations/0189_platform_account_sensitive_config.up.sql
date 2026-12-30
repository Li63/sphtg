-- 0189 · 平台账号敏感发布参数独立加密存储。
--
-- 非敏感的板块/分类/频道继续保存在 extra_config JSON；电话、地址等由应用层
-- AES-256-GCM 加密后写入本列。NULL 表示历史账号尚未配置，便于无停机兼容升级。
ALTER TABLE `platform_accounts`
  ADD COLUMN `sensitive_config_cipher` MEDIUMTEXT NULL
    COMMENT '账号级敏感发布参数 AES-256-GCM 密文(JSON)'
    AFTER `cookies_cipher`;
