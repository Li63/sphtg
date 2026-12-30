-- 回退到 0164 后的行为：明文拉取副本不再启用视图锁。
-- 存量密文副本继续保持锁定，避免把密文当正文下发。
UPDATE `prompt_templates`
SET `content_locked` = 0
WHERE `source_system_id` > 0
  AND `content_locked` = 1
  AND `content_encrypted` = 0;
