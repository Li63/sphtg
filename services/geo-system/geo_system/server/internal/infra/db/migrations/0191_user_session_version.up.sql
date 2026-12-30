-- 用户安全状态版本。停用、重置密码或改角色时递增；JWT 中的 ver 必须与此值一致。
-- 默认 0 使迁移前未携带 ver 的存量 token 在首次安全变更前继续有效。
ALTER TABLE `users`
  ADD COLUMN `session_version` BIGINT UNSIGNED NOT NULL DEFAULT 0
  AFTER `status`;
