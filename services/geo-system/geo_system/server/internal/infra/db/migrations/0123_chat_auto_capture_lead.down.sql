-- 回滚 0123。
ALTER TABLE `leads` DROP INDEX `idx_leads_tenant_visitor`;
ALTER TABLE `chat_settings` DROP COLUMN `auto_capture_lead`;
