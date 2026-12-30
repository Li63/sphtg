ALTER TABLE `selfmedia_login_sessions`
  ADD COLUMN `proxy_id` BIGINT UNSIGNED NOT NULL DEFAULT 0
    COMMENT '登录/远程浏览会话创建时锁定的 proxy_pool.id;会话内不得切换' AFTER `account_id`,
  ADD KEY `idx_selfmedia_login_proxy` (`proxy_id`);
