ALTER TABLE `meiti_providers`
  ADD COLUMN `callback_relay_enabled` TINYINT NOT NULL DEFAULT 0
    COMMENT '是否同步转发同账号回调' AFTER `base_url`,
  ADD COLUMN `callback_relay_base_url` VARCHAR(500) NOT NULL DEFAULT ''
    COMMENT '回调转发目标 HTTPS origin' AFTER `callback_relay_enabled`;
