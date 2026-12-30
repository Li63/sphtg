-- ============================================================================
-- 0144 · 微信公众号推送规则表(取代 wechat_official_accounts 上硬编码的
-- push_*_enabled / *_template_id / alarm_score_threshold 列)。
--
-- 重构:公众号能力从「企业自有号」整体调转到「上级代理/中心号」。推送规则按
-- 【代理/中心号】× 【业务事件】一行,决定是否推送、用哪个已审核模板、附加阈值。
-- 推送目标 = 绑定到目标企业的运营关注者(wechat_followers.is_operator=1 且
-- bound_tenant_id=企业 id)。模板消息需认证服务号后台已审核 template_id。
-- ============================================================================

CREATE TABLE IF NOT EXISTS `wechat_push_rules` (
  `id`            BIGINT      NOT NULL AUTO_INCREMENT,
  `mp_account_id` BIGINT      NOT NULL COMMENT '指向 wechat_official_accounts(代理/中心号)',
  `event_type`    VARCHAR(40) NOT NULL COMMENT '业务事件类型(见 wechatmp 常量 Event*)',
  `enabled`       TINYINT(1)  NOT NULL DEFAULT 0,
  `template_id`   VARCHAR(64) NOT NULL DEFAULT '' COMMENT '微信后台已审核模板 template_id',
  `threshold_int` INT         NOT NULL DEFAULT 0  COMMENT '告警类阈值(如评分线);非告警事件忽略',
  `created_at`    DATETIME    NOT NULL,
  `updated_at`    DATETIME    NOT NULL,
  PRIMARY KEY (`id`),
  UNIQUE KEY `uniq_account_event` (`mp_account_id`, `event_type`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COMMENT='微信公众号推送规则(代理/中心号 × 事件)';

-- 回填:把现有三组开关迁成规则行(仅 platform/agent 号;tenant 号即将废弃,不回填)。
INSERT INTO `wechat_push_rules` (`mp_account_id`,`event_type`,`enabled`,`template_id`,`threshold_int`,`created_at`,`updated_at`)
SELECT `id`,'metric_report',`push_report_enabled`,`report_template_id`,0,NOW(),NOW()
  FROM `wechat_official_accounts`
  WHERE `owner_type` IN ('platform','agent') AND (`push_report_enabled`=1 OR `report_template_id`<>'');

INSERT INTO `wechat_push_rules` (`mp_account_id`,`event_type`,`enabled`,`template_id`,`threshold_int`,`created_at`,`updated_at`)
SELECT `id`,'publish_batch_done',`push_batch_enabled`,`batch_template_id`,0,NOW(),NOW()
  FROM `wechat_official_accounts`
  WHERE `owner_type` IN ('platform','agent') AND (`push_batch_enabled`=1 OR `batch_template_id`<>'');

INSERT INTO `wechat_push_rules` (`mp_account_id`,`event_type`,`enabled`,`template_id`,`threshold_int`,`created_at`,`updated_at`)
SELECT `id`,'metric_alarm',`push_alarm_enabled`,`alarm_template_id`,`alarm_score_threshold`,NOW(),NOW()
  FROM `wechat_official_accounts`
  WHERE `owner_type` IN ('platform','agent') AND (`push_alarm_enabled`=1 OR `alarm_template_id`<>'');
