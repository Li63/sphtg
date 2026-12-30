-- 给扫码登录会话加 debug 字段:让客户在 portal 端能看到 chromium 当前画面、
-- 当前 URL、每条登录态 rule 的命中情况;并且能手动点"我已登录"按钮强制收 cookies,
-- 兜底自动判定不准的情况(豆包/DeepSeek 在风控强的代理下偶发判不准)。
--
-- 字段语义:
--   debug_enabled     1=客户在创建 session 时勾选了"调试模式",worker 才会写下面四个字段
--   debug_screenshot  base64 全屏 PNG 截图(每 5s 更新一次,跟 loginTick 同步)
--   debug_url         worker 当前 chromium 页面的真实 URL(location.href)
--   debug_rule_status describeLoginCheckStatus 输出的 JSON 数组,每条 rule 命中/未命中
--   manual_confirm    1=客户点了"我已登录"按钮 → worker 跳过自动判定直接 collectCookies
ALTER TABLE `metric_login_sessions`
  ADD COLUMN `debug_enabled` TINYINT(1) NOT NULL DEFAULT 0
    COMMENT '是否启用调试模式(客户勾选)',
  ADD COLUMN `debug_screenshot` MEDIUMTEXT NULL
    COMMENT 'debug 模式下 worker 推送的全屏 base64 PNG 截图',
  ADD COLUMN `debug_url` VARCHAR(500) NOT NULL DEFAULT ''
    COMMENT 'debug 模式下 worker 当前页面 URL',
  ADD COLUMN `debug_rule_status` TEXT NULL
    COMMENT 'debug 模式下每条登录态 rule 命中情况(JSON 数组)',
  ADD COLUMN `manual_confirm` TINYINT(1) NOT NULL DEFAULT 0
    COMMENT '客户是否手动确认已登录(1=worker 跳过自动判定直接收 cookies)';
