-- ============================================================================
-- 用户/组织 唯一性体检脚本（只读，不修改任何数据）
--
-- 背景：现有唯一索引为 (xxx, deleted_at) 复合键，活跃行 deleted_at=NULL。
-- MySQL 复合唯一索引中任一列为 NULL 即不参与唯一性判定（NULL != NULL），
-- 故这些约束对活跃账号实际"不生效"，生产库可能已存在重复活跃数据。
--
-- 上线"仅活跃行唯一"的生成列索引前，必须先用本脚本确认无重复，否则
-- ALTER TABLE 加唯一索引会报 1062 Duplicate entry 失败。
--
-- 用法：在生产/预发库直接执行，逐段查看结果。全部返回 0 行 = 可安全加约束。
-- ============================================================================

-- 1) 重复的"活跃邮箱"（最关键：email 是登录凭证，重复会导致登录串号）
SELECT email,
       COUNT(*)                AS dup_count,
       GROUP_CONCAT(id ORDER BY id)        AS user_ids,
       GROUP_CONCAT(role ORDER BY id)      AS roles,
       GROUP_CONCAT(tenant_id ORDER BY id) AS tenant_ids
FROM users
WHERE deleted_at IS NULL
  AND email <> ''
GROUP BY email
HAVING COUNT(*) > 1
ORDER BY dup_count DESC, email;

-- 2) 同一租户内重复的"活跃 username"
SELECT tenant_id,
       username,
       COUNT(*)                       AS dup_count,
       GROUP_CONCAT(id ORDER BY id)   AS user_ids,
       GROUP_CONCAT(role ORDER BY id) AS roles
FROM users
WHERE deleted_at IS NULL
GROUP BY tenant_id, username
HAVING COUNT(*) > 1
ORDER BY dup_count DESC, tenant_id;

-- 3) 重复的"活跃企业/代理名称"（organizations.name 本应全局唯一）
SELECT name,
       COUNT(*)                            AS dup_count,
       GROUP_CONCAT(id ORDER BY id)        AS org_ids,
       GROUP_CONCAT(org_type ORDER BY id)  AS org_types
FROM organizations
WHERE deleted_at IS NULL
GROUP BY name
HAVING COUNT(*) > 1
ORDER BY dup_count DESC, name;

-- 4) 重复的手机号（当前完全无约束；将来若上短信登录会串号）
SELECT phone,
       COUNT(*)                     AS dup_count,
       GROUP_CONCAT(id ORDER BY id) AS user_ids
FROM users
WHERE deleted_at IS NULL
  AND phone <> ''
GROUP BY phone
HAVING COUNT(*) > 1
ORDER BY dup_count DESC;

-- 5) 0002 迁移兜底埋雷自检：不同租户同 username 且 email 为空，
--    曾被填成 <username>@local.invalid 会互相撞车。这里找出仍为空或占位的邮箱。
SELECT id, tenant_id, username, email, role
FROM users
WHERE deleted_at IS NULL
  AND (email = '' OR email IS NULL OR email LIKE '%@local.invalid')
ORDER BY tenant_id, username;

-- 6) 汇总：一眼看清各类重复总量（每行 dup_groups=0 即该维度无重复）
SELECT 'active_email' AS dimension,
       COUNT(*)       AS dup_groups
FROM (SELECT email FROM users WHERE deleted_at IS NULL AND email <> ''
      GROUP BY email HAVING COUNT(*) > 1) t
UNION ALL
SELECT 'active_tenant_username',
       COUNT(*)
FROM (SELECT tenant_id, username FROM users WHERE deleted_at IS NULL
      GROUP BY tenant_id, username HAVING COUNT(*) > 1) t
UNION ALL
SELECT 'active_org_name',
       COUNT(*)
FROM (SELECT name FROM organizations WHERE deleted_at IS NULL
      GROUP BY name HAVING COUNT(*) > 1) t
UNION ALL
SELECT 'active_phone',
       COUNT(*)
FROM (SELECT phone FROM users WHERE deleted_at IS NULL AND phone <> ''
      GROUP BY phone HAVING COUNT(*) > 1) t;
