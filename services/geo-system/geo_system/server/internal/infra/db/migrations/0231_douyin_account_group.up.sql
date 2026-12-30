ALTER TABLE platform_accounts
  ADD COLUMN douyin_group_id BIGINT UNSIGNED NOT NULL DEFAULT 0
    COMMENT '同一抖音登录的图文与文章账号组;0=未配对',
  ADD COLUMN douyin_group_active_key VARCHAR(100)
    GENERATED ALWAYS AS (
      CASE WHEN douyin_group_id > 0 AND deleted_at IS NULL
           THEN CONCAT(tenant_id, ':', douyin_group_id, ':', platform_code)
           ELSE NULL END) STORED,
  ADD KEY idx_platform_accounts_douyin_group (tenant_id, douyin_group_id, platform_code),
  ADD UNIQUE KEY uk_platform_accounts_douyin_group_active (douyin_group_active_key);

ALTER TABLE selfmedia_login_sessions
  ADD COLUMN expected_peer_credential_version BIGINT UNSIGNED NOT NULL DEFAULT 0
    COMMENT '同一抖音登录组另一入口的凭据版本快照';
