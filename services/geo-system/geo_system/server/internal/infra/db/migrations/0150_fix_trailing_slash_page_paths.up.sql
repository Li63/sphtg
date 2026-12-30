-- ============================================================================
-- 0150 · 修复历史页面 path 末尾多余斜杠(导致页面 404 的存量自愈)
--
-- 背景:企业官网页面 path 是对外路由 /s/{slug}{path} 的匹配键。对外渲染入口
-- (siterender.normalizeSubPath)会把请求路径末尾斜杠剥掉再查库(/about/ → 查 /about),
-- 但旧版 CreatePage/UpdatePage 原样存储用户输入,末尾带斜杠的 path(如 "/about/")就永远
-- 匹配不到 → 新建的页面打开是 404。
--
-- 根因已在应用层收口(CreatePage/UpdatePage 写入前统一走 site.CanonicalPagePath 归一,
-- 与渲染侧 normalizeSubPath 共用同一函数)。这里把「存量」末尾带斜杠的 path 一并治理。
--
-- 判定:活跃页面(deleted_at IS NULL)且 path 以 '/' 结尾且 path <> '/'(根首页不动)。
-- 归一:去掉末尾所有 '/'(TRIM TRAILING);若去后为空(形如 "///")则跳过,不动。
--
-- 冲突安全(pages 有唯一键 uk_pages_active_site_path (site_id, uniq_path=path)):归一后可能撞车,
-- 直接改名会触发 1062 让整条迁移失败并置 schema_migrations dirty(阻断全平台部署,且恰恰死在
-- 它要治理的脏数据上)。故用两道反连接(anti-join)只治理「安全可归一」的行:
--   q:同站点已存在【原样即为规范目标】的活跃页面(既有 /about 又有 /about/)→ 跳过带斜杠副本;
--   r:同站点存在【更小 id、归一后目标相同】的活跃兄弟(如 /about/ 与 /about// 都归一到 /about)
--      → 每个 (site_id, 目标) 只保留最小 id 那一行治理,其余保持原样(与 0082 的 MIN(id) 去重同款)。
-- 被跳过的斜杠副本成为不可达死数据(其规范路径本就由保留行提供),但迁移绝不因撞唯一键而失败。
-- 审计 SELECT 与 UPDATE 派生表使用【完全一致】的谓词,保证「审计集合 == 实际治理集合」。
-- 旧值写入 user_uniqueness_audit 便于人工核对。
-- ============================================================================

-- 1) 审计留痕:记录即将被纠正的末尾斜杠 path 旧值(仅无冲突、可安全归一、每目标最小 id 的行)。
INSERT INTO `user_uniqueness_audit` (`entity`, `entity_id`, `field`, `old_value`, `new_value`, `reason`)
SELECT 'page', p.`id`, 'path', p.`path`, TRIM(TRAILING '/' FROM p.`path`), 'trailing_slash_page_path_autoheal'
FROM `pages` p
LEFT JOIN `pages` q
  ON q.`site_id` = p.`site_id`
 AND q.`deleted_at` IS NULL
 AND q.`id` <> p.`id`
 AND q.`path` = TRIM(TRAILING '/' FROM p.`path`)
LEFT JOIN `pages` r
  ON r.`site_id` = p.`site_id`
 AND r.`deleted_at` IS NULL
 AND r.`id` < p.`id`
 AND TRIM(TRAILING '/' FROM r.`path`) = TRIM(TRAILING '/' FROM p.`path`)
WHERE p.`deleted_at` IS NULL
  AND p.`path` LIKE '%/'
  AND p.`path` <> '/'
  AND TRIM(TRAILING '/' FROM p.`path`) <> ''
  AND q.`id` IS NULL
  AND r.`id` IS NULL;

-- 2) 归一:去掉末尾斜杠。用「派生表 + GROUP BY 强制物化」规避 MySQL「不能在子查询里引用
--    被 UPDATE 的目标表」限制(与 0082 同款写法)。q/r 两道反连接确保每个 (site_id, 目标)
--    至多治理一行且目标未被占用 → 绝不触发 uk_pages_active_site_path 的 1062。
UPDATE `pages` p
JOIN (
  SELECT p2.`id` AS pid, TRIM(TRAILING '/' FROM p2.`path`) AS newpath
  FROM `pages` p2
  LEFT JOIN `pages` q
    ON q.`site_id` = p2.`site_id`
   AND q.`deleted_at` IS NULL
   AND q.`id` <> p2.`id`
   AND q.`path` = TRIM(TRAILING '/' FROM p2.`path`)
  LEFT JOIN `pages` r
    ON r.`site_id` = p2.`site_id`
   AND r.`deleted_at` IS NULL
   AND r.`id` < p2.`id`
   AND TRIM(TRAILING '/' FROM r.`path`) = TRIM(TRAILING '/' FROM p2.`path`)
  WHERE p2.`deleted_at` IS NULL
    AND p2.`path` LIKE '%/'
    AND p2.`path` <> '/'
    AND TRIM(TRAILING '/' FROM p2.`path`) <> ''
    AND q.`id` IS NULL
    AND r.`id` IS NULL
  GROUP BY p2.`id`, newpath
) d ON p.`id` = d.pid
SET p.`path` = d.newpath, p.`updated_at` = NOW();
