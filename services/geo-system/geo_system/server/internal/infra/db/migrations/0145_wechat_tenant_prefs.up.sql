-- ============================================================================
-- 0145 · 企业级通知偏好。企业客户在门户「运营学堂」可勾选想接收哪些类业务通知。
-- 推送判定 = 上级(代理/中心)号 wechat_push_rules.enabled 且 企业未在此关闭该类
-- (无行 = 默认开)。仅作"减法"开关,不能开启上级未启用的事件。
-- ============================================================================

CREATE TABLE IF NOT EXISTS `wechat_tenant_prefs` (
  `tenant_id`  BIGINT      NOT NULL COMMENT '企业 organizations.id',
  `event_type` VARCHAR(40) NOT NULL COMMENT '业务事件类型(见 wechatmp 常量 Event*)',
  `enabled`    TINYINT(1)  NOT NULL DEFAULT 1,
  `updated_at` DATETIME    NOT NULL,
  PRIMARY KEY (`tenant_id`, `event_type`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COMMENT='企业级微信通知偏好(减法开关)';
