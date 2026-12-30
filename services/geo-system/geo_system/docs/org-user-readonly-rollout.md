# 企业只读成员上线核对

本次权限调整复用现有角色：`org_admin` 是企业所有者，`org_user` 是企业只读成员。上线后，所有存量 `org_user` 都会立即按只读权限执行；确实需要企业写权限的账号，应在上线前由平台或代理侧调整为 `org_admin`。

## 上线前只读核对

以下 SQL 只统计分布，不修改业务数据：

```sql
-- 按企业、状态统计即将变为只读的成员。
SELECT tenant_id, status, COUNT(*) AS user_count
FROM users
WHERE role = 'org_user' AND deleted_at IS NULL
GROUP BY tenant_id, status
ORDER BY tenant_id, status;

-- 统计自媒体账号的创建人分布；created_by=0 是历史归属不明确账号。
SELECT tenant_id, created_by, COUNT(*) AS account_count
FROM platform_accounts
WHERE deleted_at IS NULL
GROUP BY tenant_id, created_by
ORDER BY tenant_id, created_by;

-- 检查创建人已经不存在或不属于同一企业的历史账号。
SELECT pa.tenant_id, pa.created_by, COUNT(*) AS account_count
FROM platform_accounts AS pa
LEFT JOIN users AS u
  ON u.id = pa.created_by
 AND u.tenant_id = pa.tenant_id
 AND u.deleted_at IS NULL
WHERE pa.deleted_at IS NULL
  AND pa.created_by <> 0
  AND u.id IS NULL
GROUP BY pa.tenant_id, pa.created_by
ORDER BY pa.tenant_id, pa.created_by;
```

`created_by=0`、创建人已失效或管理员创建的账号不自动转移；账号清单对企业成员可见，但没有明确创建人的账号不能由成员重新登录或接管。不要用批量 SQL 猜测并回填账号归属。

## 发布顺序

1. 备份数据库并保存上述统计结果。
2. 执行迁移 `0191_user_session_version.up.sql`，为用户增加会话版本字段。
3. 同批发布 Server 和 Portal，避免新旧权限短暂不一致。
4. 分别使用 `org_admin`、存量 `org_user` 和新建 `org_user` 做验收：成员写请求应返回 HTTP 403、`code=read_only_member`；停用、重置密码和角色变化后，旧 Token 的下一次请求应返回 HTTP 401、`code=session_revoked`。
5. 核对成员导出的媒体发布记录没有“文章费用”列，接口 JSON 中没有 `extra.price`、钱包数据或发布目标配置。
6. 核对同企业成员可以看到企业全部自媒体账号，但不能通过账号 ID、登录会话 ID 或 Viewer 连接接管其他成员的登录态；重新登录仅对账号创建人开放。

## 回滚边界

数据库迁移的 down 脚本只删除 `session_version` 字段。若应用需要回滚，Server 与 Portal 应成对回滚；不要只回滚权限中间件或只回滚前端。回滚不会改变 `platform_accounts.created_by`，也不会自动恢复或转移任何账号归属。
