-- ============================================================================
-- 0080 · 用户 / 组织 唯一性硬化(去重 + 审计 + 生成列唯一索引)
--
-- 背景缺陷:
--   现有唯一键全是 (字段, deleted_at) 复合形式:
--     users.uk_email_alive            (email, deleted_at)
--     users.uk_tenant_username_alive  (tenant_id, username, deleted_at)
--     organizations.uk_name_alive     (name, deleted_at)
--   活跃行 deleted_at=NULL。MySQL 复合唯一索引中任一列为 NULL 即不参与唯一判定
--   (NULL != NULL),故这些约束对所有活跃行"不生效"——活跃账号可同邮箱/同名,
--   登录可串号。生产库可能已存在重复活跃数据。
--
-- 修法(沿用 0067 agent_brandings 的 STORED 生成列范式):
--   1) 先把存量重复的活跃数据去重(保留每组最早 id 的原值,其余改成确定性占位值),
--      改动前后写入 user_uniqueness_audit 审计表,超管可查可手工还原;
--   2) 再加"仅活跃行唯一"的 STORED 生成列 + UNIQUE:
--        活跃行 → 真实值,DB 层强制唯一;软删行 → NULL,允许多个(软删后可重用)。
--   旧的 (字段, deleted_at) 索引保留不动(无害,仅冗余)。
--
-- 兼容 MySQL 5.7.6+(STORED 生成列 + 其上建索引;聚合派生表强制物化,无 1093)。
-- 注:去重对重复组的"非最早"账号:邮箱置为 dup{id}@dup.invalid(需联系管理员重设),
--     用户名/组织名加 _d{id}/_dup{id} 后缀。原值全部留痕在 user_uniqueness_audit。
-- ============================================================================

-- ─── 0. 审计表:记录每一次去重改写,保留原值以便人工还原 ─────────────────────
CREATE TABLE IF NOT EXISTS `user_uniqueness_audit` (
  `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `entity` VARCHAR(20) NOT NULL COMMENT 'user / org',
  `entity_id` BIGINT UNSIGNED NOT NULL,
  `field` VARCHAR(30) NOT NULL COMMENT 'email / username / name',
  `old_value` VARCHAR(255) NOT NULL,
  `new_value` VARCHAR(255) NOT NULL,
  `reason` VARCHAR(60) NOT NULL,
  `created_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  PRIMARY KEY (`id`),
  KEY `idx_entity` (`entity`, `entity_id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci COMMENT='唯一性硬化去重审计(0080)';

-- ─── 1. 去重:活跃用户重复邮箱 ──────────────────────────────────────────────
-- 保留每组最早 id 的原邮箱;其余置为确定性占位 dup{id}@dup.invalid(全局唯一、明显无效)。
INSERT INTO `user_uniqueness_audit` (`entity`, `entity_id`, `field`, `old_value`, `new_value`, `reason`)
SELECT 'user', u.`id`, 'email', u.`email`, CONCAT('dup', u.`id`, '@dup.invalid'), 'duplicate_active_email'
FROM `users` u
JOIN (
  SELECT `email`, MIN(`id`) AS keep_id
  FROM `users`
  WHERE `deleted_at` IS NULL AND `email` <> ''
  GROUP BY `email`
  HAVING COUNT(*) > 1
) d ON u.`email` = d.`email` AND u.`id` <> d.keep_id
WHERE u.`deleted_at` IS NULL;

UPDATE `users` u
JOIN (
  SELECT `email`, MIN(`id`) AS keep_id
  FROM `users`
  WHERE `deleted_at` IS NULL AND `email` <> ''
  GROUP BY `email`
  HAVING COUNT(*) > 1
) d ON u.`email` = d.`email` AND u.`id` <> d.keep_id
SET u.`email` = CONCAT('dup', u.`id`, '@dup.invalid')
WHERE u.`deleted_at` IS NULL;

-- ─── 2. 去重:活跃用户同租户重复用户名 ──────────────────────────────────────
-- 保留每组(tenant_id, username)最早 id;其余加 _d{id} 后缀(LEFT 截断保证不超 80)。
INSERT INTO `user_uniqueness_audit` (`entity`, `entity_id`, `field`, `old_value`, `new_value`, `reason`)
SELECT 'user', u.`id`, 'username', u.`username`, CONCAT(LEFT(u.`username`, 50), '_d', u.`id`), 'duplicate_active_username'
FROM `users` u
JOIN (
  SELECT `tenant_id`, `username`, MIN(`id`) AS keep_id
  FROM `users`
  WHERE `deleted_at` IS NULL
  GROUP BY `tenant_id`, `username`
  HAVING COUNT(*) > 1
) d ON u.`tenant_id` = d.`tenant_id` AND u.`username` = d.`username` AND u.`id` <> d.keep_id
WHERE u.`deleted_at` IS NULL;

UPDATE `users` u
JOIN (
  SELECT `tenant_id`, `username`, MIN(`id`) AS keep_id
  FROM `users`
  WHERE `deleted_at` IS NULL
  GROUP BY `tenant_id`, `username`
  HAVING COUNT(*) > 1
) d ON u.`tenant_id` = d.`tenant_id` AND u.`username` = d.`username` AND u.`id` <> d.keep_id
SET u.`username` = CONCAT(LEFT(u.`username`, 50), '_d', u.`id`)
WHERE u.`deleted_at` IS NULL;

-- ─── 3. 去重:活跃组织重复名称 ──────────────────────────────────────────────
-- 保留每组最早 id;其余加 _dup{id} 后缀(LEFT 截断保证不超 120)。
INSERT INTO `user_uniqueness_audit` (`entity`, `entity_id`, `field`, `old_value`, `new_value`, `reason`)
SELECT 'org', o.`id`, 'name', o.`name`, CONCAT(LEFT(o.`name`, 90), '_dup', o.`id`), 'duplicate_active_org_name'
FROM `organizations` o
JOIN (
  SELECT `name`, MIN(`id`) AS keep_id
  FROM `organizations`
  WHERE `deleted_at` IS NULL
  GROUP BY `name`
  HAVING COUNT(*) > 1
) d ON o.`name` = d.`name` AND o.`id` <> d.keep_id
WHERE o.`deleted_at` IS NULL;

UPDATE `organizations` o
JOIN (
  SELECT `name`, MIN(`id`) AS keep_id
  FROM `organizations`
  WHERE `deleted_at` IS NULL
  GROUP BY `name`
  HAVING COUNT(*) > 1
) d ON o.`name` = d.`name` AND o.`id` <> d.keep_id
SET o.`name` = CONCAT(LEFT(o.`name`, 90), '_dup', o.`id`)
WHERE o.`deleted_at` IS NULL;

-- ─── 4. 加"仅活跃行唯一"的生成列 + UNIQUE ─────────────────────────────────
-- 活跃且非空 → 真实邮箱(强制唯一);软删或空邮箱 → NULL(允许多个)。
ALTER TABLE `users`
  ADD COLUMN `uniq_email` VARCHAR(120)
    GENERATED ALWAYS AS (IF(`deleted_at` IS NULL AND `email` <> '', `email`, NULL)) STORED
    COMMENT '活跃且非空邮箱唯一约束用(空/软删转 NULL)',
  ADD UNIQUE KEY `uk_users_active_email` (`uniq_email`);

-- 活跃 → username(按租户唯一);软删 → NULL。
ALTER TABLE `users`
  ADD COLUMN `uniq_username` VARCHAR(80)
    GENERATED ALWAYS AS (IF(`deleted_at` IS NULL, `username`, NULL)) STORED
    COMMENT '活跃用户名唯一约束用(软删转 NULL)',
  ADD UNIQUE KEY `uk_users_active_tenant_username` (`tenant_id`, `uniq_username`);

-- 活跃 → name(全局唯一);软删 → NULL。
ALTER TABLE `organizations`
  ADD COLUMN `uniq_name` VARCHAR(120)
    GENERATED ALWAYS AS (IF(`deleted_at` IS NULL, `name`, NULL)) STORED
    COMMENT '活跃组织名唯一约束用(软删转 NULL)',
  ADD UNIQUE KEY `uk_orgs_active_name` (`uniq_name`);
