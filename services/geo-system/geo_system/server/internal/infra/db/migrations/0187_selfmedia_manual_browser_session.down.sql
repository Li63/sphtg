ALTER TABLE selfmedia_login_sessions
  DROP INDEX uk_selfmedia_manual_active_account,
  DROP COLUMN manual_active_account_id;
