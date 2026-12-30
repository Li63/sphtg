-- ============================================================================
-- 0141 · 微信公众号自定义菜单 + 自动回复(需求4)。
--
-- 背景:系统一旦在微信公众平台填了「服务器配置(回调 URL + Token)」,平台内置的自动回复/被关注
-- 回复/关键词回复就会失效(用户截图提示),必须由本系统在回调里自实现。自定义菜单则调
-- cgi-bin/menu/create 接口下发。
--
-- wechat_menus       :每个公众号一棵菜单树 JSON(最多 3 个一级、每个最多 5 个二级)+ 发布状态。
-- wechat_auto_replies:被关注回复(subscribe,单条)/ 关键词回复(keyword,多条)/ 收到消息默认回复
--                     (default,单条);content_type 先支持 text。索引 (mp_account_id, reply_type, enabled)
--                     保证微信被动回复 5s 内匹配走索引。
-- ============================================================================

CREATE TABLE IF NOT EXISTS `wechat_menus` (
  `id`             BIGINT NOT NULL AUTO_INCREMENT,
  `mp_account_id`  BIGINT NOT NULL COMMENT '所属公众号(wechat_official_accounts.id)',
  `menu_json`      MEDIUMTEXT NOT NULL COMMENT '菜单按钮树 JSON(微信 menu/create 的 button 数组)',
  `status`         VARCHAR(20) NOT NULL DEFAULT 'draft' COMMENT 'draft=未发布 / published=已下发微信 / failed=下发失败',
  `last_error`     VARCHAR(500) NOT NULL DEFAULT '' COMMENT '最近一次下发失败原因',
  `last_synced_at` DATETIME NULL COMMENT '最近成功下发时间',
  `created_at`     DATETIME NOT NULL,
  `updated_at`     DATETIME NOT NULL,
  PRIMARY KEY (`id`),
  UNIQUE KEY `uniq_mp_account` (`mp_account_id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COMMENT='微信公众号自定义菜单(每号一棵树)';

CREATE TABLE IF NOT EXISTS `wechat_auto_replies` (
  `id`            BIGINT NOT NULL AUTO_INCREMENT,
  `mp_account_id` BIGINT NOT NULL COMMENT '所属公众号',
  `reply_type`    VARCHAR(16) NOT NULL COMMENT 'subscribe=被关注回复 / keyword=关键词回复 / default=收到消息默认回复',
  `keyword`       VARCHAR(120) NOT NULL DEFAULT '' COMMENT 'reply_type=keyword 时的触发词',
  `match_mode`    VARCHAR(16) NOT NULL DEFAULT 'equal' COMMENT 'equal=全等 / contains=包含(仅 keyword)',
  `content_type`  VARCHAR(16) NOT NULL DEFAULT 'text' COMMENT '回复内容类型(先支持 text)',
  `content`       MEDIUMTEXT NOT NULL COMMENT '回复内容',
  `priority`      INT NOT NULL DEFAULT 0 COMMENT '关键词匹配优先级(大者先匹配)',
  `enabled`       TINYINT(1) NOT NULL DEFAULT 1,
  `created_at`    DATETIME NOT NULL,
  `updated_at`    DATETIME NOT NULL,
  PRIMARY KEY (`id`),
  KEY `idx_match` (`mp_account_id`, `reply_type`, `enabled`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COMMENT='微信公众号自动回复规则(被关注/关键词/默认)';
