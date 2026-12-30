-- 0111 · selfmedia_login_sessions 新增「登录目标账号」target_account_id。
--
-- 支持「同平台多账号」:登录会话区分两种意图 ——
--   target_account_id = 0  → 新增账号:saveAccountFromLogin 新建一行(同平台已有账号时自动编号命名),
--                            不再覆盖该平台已有账号的登录态(旧「一平台一账号」行为根因);
--   target_account_id > 0  → 重新登录:刷新指定 platform_accounts.id 的 cookies(保留账号名/每日上限等),
--                            用于登录态失效后原地恢复,不新建第二行。
--
-- 与既有 account_id 列分工明确:account_id 是「登录成功后写入的账号 id」(输出);
-- target_account_id 是「登录前指定要刷新哪个账号」(输入)。语义不同故单列,不复用 account_id。
ALTER TABLE `selfmedia_login_sessions`
  ADD COLUMN `target_account_id` BIGINT UNSIGNED NOT NULL DEFAULT 0
    COMMENT '登录目标账号:0=新增账号 >0=重新登录刷新该 platform_accounts.id' AFTER `account_id`;
