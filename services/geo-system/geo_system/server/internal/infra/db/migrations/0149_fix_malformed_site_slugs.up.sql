-- ============================================================================
-- 0149 · 修复历史误填的站点 slug(畸形 slug 自愈)
--
-- 背景:站点 slug 是对外路由 /s/{slug}/ 的路径段。旧版创建表单让企业「手填」slug
-- (输入框带灰色「/s/」前缀提示),有企业把整段 /s/al 一起粘进来,slug 入库成「/s/al」:
--   - 前端 `${origin}/s/${slug}/` 拼出 https://host/s//s/al/ 这类畸形链接;
--   - gin 路由 /s/:slug 按段取值会取到空/错误 slug → GetSiteForPublic 查不到 → 官网 404 打不开。
--
-- 根因已在应用层修掉(slug 改为「系统自动生成、企业零感知」,留空即生成全局唯一 t{租户ID};
-- 显式传入也会清洗 + 全局查重)。这里把「存量」畸形 slug 一并治理:
--   判定畸形 = 含斜杠 / 为空 / 不是单段 URL 安全字符([a-z0-9] 开头,后接 [a-z0-9-]);
--   归一为 t{租户ID}(与新版自动生成基底一致;每租户最多 1 个活跃官网 ⇒ 全局唯一,不会撞)。
--
-- 旧值写入 user_uniqueness_audit(与 0080/0082 同一张审计表),可人工核对。
-- ============================================================================

-- 1) 审计留痕:记录即将被纠正的畸形 slug 旧值。
INSERT INTO `user_uniqueness_audit` (`entity`, `entity_id`, `field`, `old_value`, `new_value`, `reason`)
SELECT 'site', `id`, 'slug', `slug`, CONCAT('t', `tenant_id`), 'malformed_site_slug_autoheal'
FROM `sites`
WHERE `deleted_at` IS NULL
  AND (
    `slug` LIKE '%/%'
    OR `slug` = ''
    OR `slug` NOT REGEXP '^[a-z0-9][a-z0-9-]*$'
  );

-- 2) 归一为 t{租户ID}。
UPDATE `sites`
SET `slug` = CONCAT('t', `tenant_id`), `updated_at` = NOW()
WHERE `deleted_at` IS NULL
  AND (
    `slug` LIKE '%/%'
    OR `slug` = ''
    OR `slug` NOT REGEXP '^[a-z0-9][a-z0-9-]*$'
  );
