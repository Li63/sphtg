ALTER TABLE selfmedia_login_sessions
  DROP COLUMN expected_peer_credential_version;

ALTER TABLE platform_accounts
  DROP KEY uk_platform_accounts_douyin_group_active,
  DROP KEY idx_platform_accounts_douyin_group,
  DROP COLUMN douyin_group_active_key,
  DROP COLUMN douyin_group_id;
