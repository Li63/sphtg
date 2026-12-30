-- 回滚 0115:移除 organizations.llm_provider_id。
ALTER TABLE `organizations`
  DROP COLUMN `llm_provider_id`;
