-- 0149 down · 不可逆数据修复,故为 no-op。
--
-- 本迁移是「纠正畸形 slug」的数据治理,没有可安全恢复的旧状态(把 /s/al 这类畸形值恢复回去
-- 只会让官网重新 404)。被纠正的 slug 旧值已留痕在 user_uniqueness_audit
-- (entity='site', field='slug', reason='malformed_site_slug_autoheal'),需要时可人工核对。
SELECT 1;
