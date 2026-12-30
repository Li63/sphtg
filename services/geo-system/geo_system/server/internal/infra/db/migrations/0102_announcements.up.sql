-- 0102_announcements.up.sql
-- 公告系统(需求1)。
--
-- 角色与受众:
--   - 超管(agent_tenant_id=0)可面向三类受众发公告:
--       direct_customers  直属客户(portal,parent_agent_id=0)
--       agents            代理(agent-web)
--       agent_customers   非直属客户(portal,parent_agent_id>0,即所有代理的客户)
--   - 代理(agent_tenant_id=该代理 id)只能面向自己的客户发公告:
--       own_customers     本代理旗下客户(portal,parent_agent_id=该代理)
--
-- 「按页面覆盖」:page_key 为目标页面路由名('' = 全部页面)。同一 page_key 下,
--   代理的 own_customers 公告优先级高于超管的 agent_customers 公告——代理在某 page_key 配了公告,
--   就隐藏超管对其客户在该 page_key 的公告(覆盖展示)。解析逻辑在 announcement/service.go。
--
-- 展示:前端按 popup_frequency(once/daily/every)弹窗 + 用户「不再提示」;状态记在 announcement_user_state。
CREATE TABLE `announcements` (
  `id`              BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `agent_tenant_id` BIGINT UNSIGNED NOT NULL DEFAULT 0 COMMENT '0=超管发布;>0=该代理(org_type=agent)发布',
  `audience`        VARCHAR(30)  NOT NULL COMMENT 'direct_customers/agents/agent_customers/own_customers',
  `page_key`        VARCHAR(60)  NOT NULL DEFAULT '' COMMENT '目标页面路由名;空=全部页面',
  `title`           VARCHAR(200) NOT NULL,
  `content`         TEXT         NOT NULL COMMENT '公告正文(纯文本,前端 white-space:pre-wrap 渲染,杜绝 XSS)',
  `level`           VARCHAR(20)  NOT NULL DEFAULT 'info' COMMENT 'info/warning/critical(影响弹窗样式)',
  `popup_frequency` VARCHAR(20)  NOT NULL DEFAULT 'once' COMMENT 'once 仅一次 / daily 每天一次 / every 每次进入都弹',
  `pinned`          TINYINT(1)   NOT NULL DEFAULT 0 COMMENT '1=置顶(公告中心列表靠前)',
  `status`          TINYINT(1)   NOT NULL DEFAULT 1 COMMENT '1=已发布 / 0=已下线(草稿/隐藏)',
  `start_at`        TIMESTAMP    NULL DEFAULT NULL COMMENT '生效起(空=立即)',
  `end_at`          TIMESTAMP    NULL DEFAULT NULL COMMENT '生效止(空=长期)',
  `created_by`      BIGINT UNSIGNED NOT NULL DEFAULT 0 COMMENT '创建者 user id',
  `created_at`      TIMESTAMP    NOT NULL DEFAULT CURRENT_TIMESTAMP,
  `updated_at`      TIMESTAMP    NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
  `deleted_at`      TIMESTAMP    NULL DEFAULT NULL,
  PRIMARY KEY (`id`),
  -- 解析受众/归属时的主查询:WHERE agent_tenant_id=? AND audience=? AND status=1 AND deleted_at IS NULL。
  KEY `idx_owner_audience` (`agent_tenant_id`, `audience`, `status`, `deleted_at`),
  KEY `idx_audience_status` (`audience`, `status`, `deleted_at`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci COMMENT='公告(超管/代理发布,按受众+页面)';

-- 每用户每公告的弹窗/不再提示状态。弹窗频率(daily/once)按 last_popped_at 判定;dismissed=1 即「不再提示」。
CREATE TABLE `announcement_user_state` (
  `id`              BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `user_id`         BIGINT UNSIGNED NOT NULL,
  `announcement_id` BIGINT UNSIGNED NOT NULL,
  `dismissed`       TINYINT(1) NOT NULL DEFAULT 0 COMMENT '1=用户选择「不再提示」(永不再弹,仍可在公告中心查看)',
  `last_popped_at`  TIMESTAMP  NULL DEFAULT NULL COMMENT '最近一次弹窗时间(频率控制用)',
  `created_at`      TIMESTAMP  NOT NULL DEFAULT CURRENT_TIMESTAMP,
  `updated_at`      TIMESTAMP  NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
  PRIMARY KEY (`id`),
  UNIQUE KEY `uk_user_announcement` (`user_id`, `announcement_id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci COMMENT='公告的每用户弹窗/不再提示状态';
