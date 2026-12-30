-- ============================================================================
-- 0013 · metric_rules
--
-- 类比 platform_publish_rules:测效果(询问 AI 平台)的平台规则也走 DB 配置 + DSL 驱动,
-- 超管在管理端能新增/编辑/启用/禁用规则,无需改 Go 代码就能接新平台。
--
-- 字段速览:
--   selectors_*    CSS 选择器候选(数组 JSON),前端可视化编辑
--   prepare_steps  发送询问"之前"要点的按钮(如 DeepSeek 的"深度思考""智能搜索")
--   done_detection 流式完成检测 DSL:
--                  { "mode":"content_stable", "stable_for_ms":4500, "interval_ms":1200,
--                    "min_length":20, "extra_js":"...返回 true 立即视为完成" }
--   screenshot     截图 DSL:
--                  { "mode":"fullpage"|"long_expand"|"element",
--                    "expand_css":"...", "scroll_repeats":4, "selector":"..." }
--   captcha        验证码识别:{ "selectors":[...], "keywords":[...] }
--
-- 初始 seed 数据(豆包 / DeepSeek)在 metric/rule/seed.go 写入(启动期幂等)。
-- ============================================================================

CREATE TABLE `metric_rules` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `platform_code` VARCHAR(40) NOT NULL,
  `platform_name` VARCHAR(80) NOT NULL,
  `enabled` TINYINT(1) NOT NULL DEFAULT 1,
  `is_system` TINYINT(1) NOT NULL DEFAULT 0 COMMENT '系统内置,删除前 admin 需二次确认',
  `home_url` VARCHAR(500) NOT NULL,
  `login_url` VARCHAR(500) NOT NULL DEFAULT '',
  `input_selectors` JSON NOT NULL COMMENT '[]string 输入框 CSS 候选',
  `send_selectors` JSON NOT NULL COMMENT '[]string 发送按钮 CSS 候选',
  `response_selectors` JSON NOT NULL COMMENT '[]string AI 答复容器 CSS',
  `logged_in_selectors` JSON NOT NULL COMMENT '[]string 登录态特征 CSS',
  `qrcode_selectors` JSON NOT NULL COMMENT '[]string 二维码图片元素 CSS',
  `captcha_config` JSON NULL COMMENT '{ selectors:[..], keywords:[..] }',
  `prepare_steps` JSON NULL COMMENT '[{action,...}] 发送前要做的动作',
  `done_detection` JSON NOT NULL COMMENT 'mode+stable_for_ms+min_length+extra_js',
  `screenshot_config` JSON NOT NULL COMMENT 'mode+expand_css+scroll_repeats+selector',
  `health_check` JSON NULL COMMENT '{ url, success_selector, expired_selector, banned_selector }',
  `ask_timeout_sec` INT NOT NULL DEFAULT 240,
  `created_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  `updated_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
  `deleted_at` TIMESTAMP NULL DEFAULT NULL,
  PRIMARY KEY (`id`),
  UNIQUE KEY `uk_platform_code` (`platform_code`, `deleted_at`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci COMMENT='测效果平台规则';
