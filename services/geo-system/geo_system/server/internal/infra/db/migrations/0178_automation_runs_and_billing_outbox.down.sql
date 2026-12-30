DROP TABLE IF EXISTS `pricing_refund_outbox`;
DROP TABLE IF EXISTS `automation_publish_intents`;
ALTER TABLE `automation_templates`
  DROP COLUMN `run_seq`,
  DROP COLUMN `last_attempt_at`,
  DROP COLUMN `last_success_at`,
  DROP COLUMN `last_error`;
DROP TABLE IF EXISTS `automation_runs`;
