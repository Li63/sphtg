-- 0150 down · 不可逆数据修复,故为 no-op。
--
-- 本迁移是「去掉页面 path 末尾多余斜杠」的数据治理,没有可安全恢复的旧状态(把 /about 恢复成
-- /about/ 只会让该页面重新 404)。被纠正的 path 旧值已留痕在 user_uniqueness_audit
-- (entity='page', field='path', reason='trailing_slash_page_path_autoheal'),需要时可人工核对。
SELECT 1;
