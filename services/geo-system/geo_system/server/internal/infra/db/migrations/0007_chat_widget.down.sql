DROP TABLE IF EXISTS `chat_messages`;
DROP TABLE IF EXISTS `chat_sessions`;
DROP TABLE IF EXISTS `chat_settings`;

ALTER TABLE `knowledge_chunks`
  DROP INDEX `idx_tenant_visibility`,
  DROP COLUMN `visibility`;
