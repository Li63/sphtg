-- ============================================================================
-- 0137 · AI 测评「登录抓账号显示名」(account_name_js)。
--
-- 动机:测评账号原命名是占位的「平台码_主账号」,看不出对应平台哪个真实用户。登录后从页面抓平台
-- 账号显示名(如 kimi「登月者2161」、z_ai「七海」、元宝「vulgar-sir」),存为 account_name(= 前端
-- 「账号备注」),账号列表一眼对得上。Python 登录 collect 时抓:优先 account_name_js(平台特有选择器),
-- 否则走通用启发式(头像邻近/user 类短文本)。多数平台零配置(走启发式);个别(z_ai)配 JS 覆盖。
--
-- metric_rules.account_name_js TEXT:返回账号显示名的 JS(IIFE);留空=走通用启发式。⚠ 仅 Python 引擎用。
-- ============================================================================
ALTER TABLE `metric_rules`
  ADD COLUMN `account_name_js` TEXT
    COMMENT '返回账号显示名的JS(登录后抓平台用户名存为账号备注);留空=走通用启发式' AFTER `citation_api`;
