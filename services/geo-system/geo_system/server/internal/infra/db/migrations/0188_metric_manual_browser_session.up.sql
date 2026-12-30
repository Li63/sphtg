ALTER TABLE `metric_login_sessions`
  ADD COLUMN `target_account_id` BIGINT UNSIGNED NOT NULL DEFAULT 0
    COMMENT '会话开始前指定账号:0=新增登录;>0=重新登录或手动浏览'
    AFTER `account_id`,
  ADD COLUMN `active_target_account_id` BIGINT UNSIGNED
    GENERATED ALWAYS AS (
      CASE
        WHEN `target_account_id` > 0
          AND `status` IN ('waiting', 'scanned')
          AND `phase` IN (
            'interactive_login', 'qr_scan', 'probing', 'captcha_pending', 'finalizing',
            'manual_browse', 'manual_saving'
          )
        THEN `target_account_id`
        ELSE NULL
      END
    ) STORED,
  ADD UNIQUE KEY `uk_metric_active_target_account` (`active_target_account_id`);
