-- 恢复模板中心拉取副本的正文保护。
-- 0164 曾把明文副本的 content_locked 清零；正文仍在本地供生成使用，
-- 这里只恢复接口/页面视图锁，不改正文及 content_encrypted 状态。
UPDATE `prompt_templates`
SET `content_locked` = 1
WHERE `source_system_id` > 0
  AND `content_locked` <> 1;
