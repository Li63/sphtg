-- ============================================================================
-- 0082 · 业务表唯一性硬化(续 0080):去重 + 审计 + 生成列唯一索引
--
-- 同 0080 缺陷:以下 (字段, deleted_at) 复合唯一索引对活跃行(deleted_at=NULL)不生效:
--   sites.uk_custom_domain_alive   (custom_domain, deleted_at)   🔴 两企业可绑同一自有域名 → 域名劫持/TLS server_name 冲突
--   sites.uk_tenant_slug_alive     (tenant_id, slug, deleted_at) 站点子路径
--   pages.uk_site_path_alive       (site_id, path, deleted_at)   页面路径
--   articles.uk_tenant_slug_alive  (tenant_id, slug, deleted_at) 文章 slug(SEO)
--   metric_rules.uk_platform_code  (platform_code, deleted_at)   平台规则
--   keyword_targets.uk_tenant_name_alive  (tenant_id, name, deleted_at)
--   conversion_goals.uk_tenant_name_alive (tenant_id, name, deleted_at)
--   article_categories.uk_tenant_name_alive (tenant_id, name, deleted_at)
--
-- 修法同 0080:先去重(保留每组最早 id 的原值,其余加 _dup{id} 后缀,改前留痕审计表),
-- 再加"仅活跃且非空"的 STORED 生成列 + UNIQUE(空值/软删 → NULL,允许多个)。
-- 复用 0080 建的审计表 user_uniqueness_audit(entity 区分实体)。旧 (字段,deleted_at) 索引保留。
--
-- 注意:custom_domain/slug 被去重后置为 *_dup{id} 会失效(不再路由/可访问),等同"解绑",
--       这是消除重复占用的正确结果;原值留痕,可人工核对后重新分配给正确的归属方。
-- ============================================================================

-- ─── 1. sites.custom_domain(全局唯一,空串不约束) 🔴 ────────────────────────
INSERT INTO `user_uniqueness_audit` (`entity`, `entity_id`, `field`, `old_value`, `new_value`, `reason`)
SELECT 'site', s.`id`, 'custom_domain', s.`custom_domain`, CONCAT(LEFT(s.`custom_domain`, 220), '_dup', s.`id`), 'duplicate_active_custom_domain'
FROM `sites` s
JOIN (
  SELECT `custom_domain`, MIN(`id`) AS keep_id
  FROM `sites` WHERE `deleted_at` IS NULL AND `custom_domain` <> ''
  GROUP BY `custom_domain` HAVING COUNT(*) > 1
) d ON s.`custom_domain` = d.`custom_domain` AND s.`id` <> d.keep_id
WHERE s.`deleted_at` IS NULL;

UPDATE `sites` s
JOIN (
  SELECT `custom_domain`, MIN(`id`) AS keep_id
  FROM `sites` WHERE `deleted_at` IS NULL AND `custom_domain` <> ''
  GROUP BY `custom_domain` HAVING COUNT(*) > 1
) d ON s.`custom_domain` = d.`custom_domain` AND s.`id` <> d.keep_id
SET s.`custom_domain` = CONCAT(LEFT(s.`custom_domain`, 220), '_dup', s.`id`)
WHERE s.`deleted_at` IS NULL;

ALTER TABLE `sites`
  ADD COLUMN `uniq_custom_domain` VARCHAR(255)
    GENERATED ALWAYS AS (IF(`deleted_at` IS NULL AND `custom_domain` <> '', `custom_domain`, NULL)) STORED
    COMMENT '活跃且非空自有域名唯一约束用',
  ADD UNIQUE KEY `uk_sites_active_custom_domain` (`uniq_custom_domain`);

-- ─── 2. sites.slug(租户内唯一) ─────────────────────────────────────────────
INSERT INTO `user_uniqueness_audit` (`entity`, `entity_id`, `field`, `old_value`, `new_value`, `reason`)
SELECT 'site', s.`id`, 'slug', s.`slug`, CONCAT(LEFT(s.`slug`, 35), '_dup', s.`id`), 'duplicate_active_site_slug'
FROM `sites` s
JOIN (
  SELECT `tenant_id`, `slug`, MIN(`id`) AS keep_id
  FROM `sites` WHERE `deleted_at` IS NULL AND `slug` <> ''
  GROUP BY `tenant_id`, `slug` HAVING COUNT(*) > 1
) d ON s.`tenant_id` = d.`tenant_id` AND s.`slug` = d.`slug` AND s.`id` <> d.keep_id
WHERE s.`deleted_at` IS NULL;

UPDATE `sites` s
JOIN (
  SELECT `tenant_id`, `slug`, MIN(`id`) AS keep_id
  FROM `sites` WHERE `deleted_at` IS NULL AND `slug` <> ''
  GROUP BY `tenant_id`, `slug` HAVING COUNT(*) > 1
) d ON s.`tenant_id` = d.`tenant_id` AND s.`slug` = d.`slug` AND s.`id` <> d.keep_id
SET s.`slug` = CONCAT(LEFT(s.`slug`, 35), '_dup', s.`id`)
WHERE s.`deleted_at` IS NULL;

ALTER TABLE `sites`
  ADD COLUMN `uniq_slug` VARCHAR(60)
    GENERATED ALWAYS AS (IF(`deleted_at` IS NULL AND `slug` <> '', `slug`, NULL)) STORED
    COMMENT '活跃且非空站点 slug 唯一约束用(按租户)',
  ADD UNIQUE KEY `uk_sites_active_tenant_slug` (`tenant_id`, `uniq_slug`);

-- ─── 3. pages.path(站点内唯一) ─────────────────────────────────────────────
INSERT INTO `user_uniqueness_audit` (`entity`, `entity_id`, `field`, `old_value`, `new_value`, `reason`)
SELECT 'page', p.`id`, 'path', p.`path`, CONCAT(LEFT(p.`path`, 170), '_dup', p.`id`), 'duplicate_active_page_path'
FROM `pages` p
JOIN (
  SELECT `site_id`, `path`, MIN(`id`) AS keep_id
  FROM `pages` WHERE `deleted_at` IS NULL AND `path` <> ''
  GROUP BY `site_id`, `path` HAVING COUNT(*) > 1
) d ON p.`site_id` = d.`site_id` AND p.`path` = d.`path` AND p.`id` <> d.keep_id
WHERE p.`deleted_at` IS NULL;

UPDATE `pages` p
JOIN (
  SELECT `site_id`, `path`, MIN(`id`) AS keep_id
  FROM `pages` WHERE `deleted_at` IS NULL AND `path` <> ''
  GROUP BY `site_id`, `path` HAVING COUNT(*) > 1
) d ON p.`site_id` = d.`site_id` AND p.`path` = d.`path` AND p.`id` <> d.keep_id
SET p.`path` = CONCAT(LEFT(p.`path`, 170), '_dup', p.`id`)
WHERE p.`deleted_at` IS NULL;

ALTER TABLE `pages`
  ADD COLUMN `uniq_path` VARCHAR(200)
    GENERATED ALWAYS AS (IF(`deleted_at` IS NULL AND `path` <> '', `path`, NULL)) STORED
    COMMENT '活跃且非空页面路径唯一约束用(按站点)',
  ADD UNIQUE KEY `uk_pages_active_site_path` (`site_id`, `uniq_path`);

-- ─── 4. articles.slug(租户内唯一,空串允许多条) ─────────────────────────────
INSERT INTO `user_uniqueness_audit` (`entity`, `entity_id`, `field`, `old_value`, `new_value`, `reason`)
SELECT 'article', a.`id`, 'slug', a.`slug`, CONCAT(LEFT(a.`slug`, 220), '_dup', a.`id`), 'duplicate_active_article_slug'
FROM `articles` a
JOIN (
  SELECT `tenant_id`, `slug`, MIN(`id`) AS keep_id
  FROM `articles` WHERE `deleted_at` IS NULL AND `slug` <> ''
  GROUP BY `tenant_id`, `slug` HAVING COUNT(*) > 1
) d ON a.`tenant_id` = d.`tenant_id` AND a.`slug` = d.`slug` AND a.`id` <> d.keep_id
WHERE a.`deleted_at` IS NULL;

UPDATE `articles` a
JOIN (
  SELECT `tenant_id`, `slug`, MIN(`id`) AS keep_id
  FROM `articles` WHERE `deleted_at` IS NULL AND `slug` <> ''
  GROUP BY `tenant_id`, `slug` HAVING COUNT(*) > 1
) d ON a.`tenant_id` = d.`tenant_id` AND a.`slug` = d.`slug` AND a.`id` <> d.keep_id
SET a.`slug` = CONCAT(LEFT(a.`slug`, 220), '_dup', a.`id`)
WHERE a.`deleted_at` IS NULL;

ALTER TABLE `articles`
  ADD COLUMN `uniq_slug` VARCHAR(255)
    GENERATED ALWAYS AS (IF(`deleted_at` IS NULL AND `slug` <> '', `slug`, NULL)) STORED
    COMMENT '活跃且非空文章 slug 唯一约束用(按租户)',
  ADD UNIQUE KEY `uk_articles_active_tenant_slug` (`tenant_id`, `uniq_slug`);

-- ─── 5. metric_rules.platform_code(全局唯一) ──────────────────────────────
INSERT INTO `user_uniqueness_audit` (`entity`, `entity_id`, `field`, `old_value`, `new_value`, `reason`)
SELECT 'metric_rule', m.`id`, 'platform_code', m.`platform_code`, CONCAT(LEFT(m.`platform_code`, 15), '_dup', m.`id`), 'duplicate_active_platform_code'
FROM `metric_rules` m
JOIN (
  SELECT `platform_code`, MIN(`id`) AS keep_id
  FROM `metric_rules` WHERE `deleted_at` IS NULL AND `platform_code` <> ''
  GROUP BY `platform_code` HAVING COUNT(*) > 1
) d ON m.`platform_code` = d.`platform_code` AND m.`id` <> d.keep_id
WHERE m.`deleted_at` IS NULL;

UPDATE `metric_rules` m
JOIN (
  SELECT `platform_code`, MIN(`id`) AS keep_id
  FROM `metric_rules` WHERE `deleted_at` IS NULL AND `platform_code` <> ''
  GROUP BY `platform_code` HAVING COUNT(*) > 1
) d ON m.`platform_code` = d.`platform_code` AND m.`id` <> d.keep_id
SET m.`platform_code` = CONCAT(LEFT(m.`platform_code`, 15), '_dup', m.`id`)
WHERE m.`deleted_at` IS NULL;

ALTER TABLE `metric_rules`
  ADD COLUMN `uniq_platform_code` VARCHAR(40)
    GENERATED ALWAYS AS (IF(`deleted_at` IS NULL AND `platform_code` <> '', `platform_code`, NULL)) STORED
    COMMENT '活跃且非空平台码唯一约束用',
  ADD UNIQUE KEY `uk_metric_rules_active_platform` (`uniq_platform_code`);

-- ─── 6. keyword_targets.name(租户内唯一) ──────────────────────────────────
INSERT INTO `user_uniqueness_audit` (`entity`, `entity_id`, `field`, `old_value`, `new_value`, `reason`)
SELECT 'keyword_target', k.`id`, 'name', k.`name`, CONCAT(LEFT(k.`name`, 170), '_dup', k.`id`), 'duplicate_active_keyword_target_name'
FROM `keyword_targets` k
JOIN (
  SELECT `tenant_id`, `name`, MIN(`id`) AS keep_id
  FROM `keyword_targets` WHERE `deleted_at` IS NULL AND `name` <> ''
  GROUP BY `tenant_id`, `name` HAVING COUNT(*) > 1
) d ON k.`tenant_id` = d.`tenant_id` AND k.`name` = d.`name` AND k.`id` <> d.keep_id
WHERE k.`deleted_at` IS NULL;

UPDATE `keyword_targets` k
JOIN (
  SELECT `tenant_id`, `name`, MIN(`id`) AS keep_id
  FROM `keyword_targets` WHERE `deleted_at` IS NULL AND `name` <> ''
  GROUP BY `tenant_id`, `name` HAVING COUNT(*) > 1
) d ON k.`tenant_id` = d.`tenant_id` AND k.`name` = d.`name` AND k.`id` <> d.keep_id
SET k.`name` = CONCAT(LEFT(k.`name`, 170), '_dup', k.`id`)
WHERE k.`deleted_at` IS NULL;

ALTER TABLE `keyword_targets`
  ADD COLUMN `uniq_name` VARCHAR(200)
    GENERATED ALWAYS AS (IF(`deleted_at` IS NULL AND `name` <> '', `name`, NULL)) STORED
    COMMENT '活跃且非空关键词矩阵名唯一约束用(按租户)',
  ADD UNIQUE KEY `uk_keyword_targets_active_name` (`tenant_id`, `uniq_name`);

-- ─── 7. conversion_goals.name(租户内唯一) ─────────────────────────────────
INSERT INTO `user_uniqueness_audit` (`entity`, `entity_id`, `field`, `old_value`, `new_value`, `reason`)
SELECT 'conversion_goal', g.`id`, 'name', g.`name`, CONCAT(LEFT(g.`name`, 90), '_dup', g.`id`), 'duplicate_active_conversion_goal_name'
FROM `conversion_goals` g
JOIN (
  SELECT `tenant_id`, `name`, MIN(`id`) AS keep_id
  FROM `conversion_goals` WHERE `deleted_at` IS NULL AND `name` <> ''
  GROUP BY `tenant_id`, `name` HAVING COUNT(*) > 1
) d ON g.`tenant_id` = d.`tenant_id` AND g.`name` = d.`name` AND g.`id` <> d.keep_id
WHERE g.`deleted_at` IS NULL;

UPDATE `conversion_goals` g
JOIN (
  SELECT `tenant_id`, `name`, MIN(`id`) AS keep_id
  FROM `conversion_goals` WHERE `deleted_at` IS NULL AND `name` <> ''
  GROUP BY `tenant_id`, `name` HAVING COUNT(*) > 1
) d ON g.`tenant_id` = d.`tenant_id` AND g.`name` = d.`name` AND g.`id` <> d.keep_id
SET g.`name` = CONCAT(LEFT(g.`name`, 90), '_dup', g.`id`)
WHERE g.`deleted_at` IS NULL;

ALTER TABLE `conversion_goals`
  ADD COLUMN `uniq_name` VARCHAR(120)
    GENERATED ALWAYS AS (IF(`deleted_at` IS NULL AND `name` <> '', `name`, NULL)) STORED
    COMMENT '活跃且非空转化目标名唯一约束用(按租户)',
  ADD UNIQUE KEY `uk_conversion_goals_active_name` (`tenant_id`, `uniq_name`);

-- ─── 8. article_categories.name(租户内唯一) ───────────────────────────────
INSERT INTO `user_uniqueness_audit` (`entity`, `entity_id`, `field`, `old_value`, `new_value`, `reason`)
SELECT 'article_category', c.`id`, 'name', c.`name`, CONCAT(LEFT(c.`name`, 35), '_dup', c.`id`), 'duplicate_active_article_category_name'
FROM `article_categories` c
JOIN (
  SELECT `tenant_id`, `name`, MIN(`id`) AS keep_id
  FROM `article_categories` WHERE `deleted_at` IS NULL AND `name` <> ''
  GROUP BY `tenant_id`, `name` HAVING COUNT(*) > 1
) d ON c.`tenant_id` = d.`tenant_id` AND c.`name` = d.`name` AND c.`id` <> d.keep_id
WHERE c.`deleted_at` IS NULL;

UPDATE `article_categories` c
JOIN (
  SELECT `tenant_id`, `name`, MIN(`id`) AS keep_id
  FROM `article_categories` WHERE `deleted_at` IS NULL AND `name` <> ''
  GROUP BY `tenant_id`, `name` HAVING COUNT(*) > 1
) d ON c.`tenant_id` = d.`tenant_id` AND c.`name` = d.`name` AND c.`id` <> d.keep_id
SET c.`name` = CONCAT(LEFT(c.`name`, 35), '_dup', c.`id`)
WHERE c.`deleted_at` IS NULL;

ALTER TABLE `article_categories`
  ADD COLUMN `uniq_name` VARCHAR(60)
    GENERATED ALWAYS AS (IF(`deleted_at` IS NULL AND `name` <> '', `name`, NULL)) STORED
    COMMENT '活跃且非空文章分类名唯一约束用(按租户)',
  ADD UNIQUE KEY `uk_article_categories_active_name` (`tenant_id`, `uniq_name`);
