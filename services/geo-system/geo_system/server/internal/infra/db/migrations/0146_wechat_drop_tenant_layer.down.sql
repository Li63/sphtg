-- 回滚 0146:恢复弃用的 push_* 列结构。
-- ⚠ 已删除的 tenant 号配置/关注者数据无法恢复(此为"彻底移除"的固有代价)。
ALTER TABLE `wechat_official_accounts`
  ADD COLUMN `push_report_enabled`    TINYINT(1)  NOT NULL DEFAULT 0,
  ADD COLUMN `push_batch_enabled`     TINYINT(1)  NOT NULL DEFAULT 0,
  ADD COLUMN `push_alarm_enabled`     TINYINT(1)  NOT NULL DEFAULT 0,
  ADD COLUMN `report_template_id`     VARCHAR(64) NOT NULL DEFAULT '',
  ADD COLUMN `batch_template_id`      VARCHAR(64) NOT NULL DEFAULT '',
  ADD COLUMN `alarm_template_id`      VARCHAR(64) NOT NULL DEFAULT '',
  ADD COLUMN `alarm_score_threshold`  INT         NOT NULL DEFAULT 60;
