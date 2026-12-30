ALTER TABLE `wechat_followers`
  DROP COLUMN `is_operator`;

ALTER TABLE `wechat_official_accounts`
  DROP COLUMN `push_report_enabled`,
  DROP COLUMN `push_batch_enabled`,
  DROP COLUMN `push_alarm_enabled`,
  DROP COLUMN `report_template_id`,
  DROP COLUMN `batch_template_id`,
  DROP COLUMN `alarm_template_id`,
  DROP COLUMN `alarm_score_threshold`;
