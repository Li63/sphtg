-- 回滚 0133。注意:若已存在 owner_type='tenant' 的企业自有号,恢复旧唯一键 (owner_type, agent_tenant_id)
-- 会因多行 (tenant,0) 撞键失败——回滚前需先清理 tenant 行(仅开发期回滚相关)。
ALTER TABLE chat_settings
  DROP COLUMN wechat_follow_auto_capture;

ALTER TABLE wechat_official_accounts
  DROP INDEX uniq_owner_tenant,
  ADD UNIQUE KEY uniq_owner (owner_type, agent_tenant_id);

ALTER TABLE wechat_official_accounts
  DROP COLUMN tenant_id;
