-- ============================================================================
-- 0138 · AI 测评「网络层账号名抽取」(account_name_api)。
--
-- 动机:doubao/deepseek/nano_ai 的账号昵称不在 DOM(也不在简单菜单),只在 profile/user-info API
-- 响应里;但该 API 带鉴权(token/签名),裸 fetch 取不到(401/404)。故 Python 登录时被动捕获页面
-- 登录后自身请求该 API 的响应,按 name_path 解析昵称,存为 account_name(= 前端账号备注)。
--
-- metric_rules.account_name_api JSON DSL:{ url_pattern, name_path }。留空=走 account_name_js/通用启发式。
-- ⚠ 仅 Python 引擎用(登录 collect 时取)。
-- ============================================================================
ALTER TABLE `metric_rules`
  ADD COLUMN `account_name_api` JSON
    COMMENT '网络层账号名抽取DSL{url_pattern,name_path};被动捕获profile API取昵称;留空=走account_name_js/启发式' AFTER `account_name_js`;
