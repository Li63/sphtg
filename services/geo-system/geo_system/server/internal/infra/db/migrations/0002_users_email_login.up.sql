-- ============================================================================
-- 0002 · 切换登录方式: tenant_id+username → email 全局唯一
--
-- 背景:
--   旧设计要求企业用户填"企业 ID + 账号"才能登录,体验极差。新设计:
--     - email 全局唯一(含软删态),作为唯一登录账号
--     - users.tenant_id 仍在,但只在登录后从 user 表查出,不再要用户输入
--     - admin/portal 渠道通过 role 区分,不再通过 tenant_id 路由
--
-- 兼容旧数据:
--   - 若旧库中存在 email='' 的 user,先用 username@local.invalid 占位填充,避免 UK 冲突
--   - 旧的 uk_tenant_username_alive 保留(防同租户重名,业务约束仍有意义)
-- ============================================================================

-- 1) 兜底:把 email 为空字符串的用户改成 <username>@local.invalid,避免下一步 UK 冲突
UPDATE `users`
SET `email` = CONCAT(`username`, '@local.invalid')
WHERE `email` = '' OR `email` IS NULL;

-- 2) 加 email 全局唯一索引(含 deleted_at,允许软删后重用 email)
ALTER TABLE `users`
  ADD UNIQUE KEY `uk_email_alive` (`email`, `deleted_at`);
