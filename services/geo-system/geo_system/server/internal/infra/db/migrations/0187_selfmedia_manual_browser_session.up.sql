ALTER TABLE selfmedia_login_sessions
  ADD COLUMN manual_active_account_id BIGINT
    GENERATED ALWAYS AS (
      CASE
        WHEN status = 'waiting'
          AND phase IN ('manual_browse', 'manual_saving')
          AND target_account_id > 0
        THEN target_account_id
        ELSE NULL
      END
    ) STORED,
  ADD UNIQUE KEY uk_selfmedia_manual_active_account (manual_active_account_id);
