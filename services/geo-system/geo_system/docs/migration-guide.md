# 数据库迁移指南

## 一、技术栈

- **工具**:`golang-migrate/migrate/v4`
- **文件**:`server/internal/infra/db/migrations/NNNN_xxx.up.sql` 与 `*.down.sql`
- **嵌入**:`//go:embed migrations` 把 SQL 一起编进 binary
- **跑迁移**:
  - 安装向导期:用一次性独立连接调 `db.RunMigrationsRaw(sqlDB)`
  - 已装态启动期:`db.AutoMigrate(gdb)` 跑 pending migration
  - 手动:`geoctl migrate up / down / status / force`(Phase 2 接入)

## 二、新增一次迁移的 SOP

### 1. 决定文件名
格式: `NNNN_short_name.up.sql` / `NNNN_short_name.down.sql`

NNNN 是 4 位递增编号,与上一份连号(不要用时间戳混杂)。`short_name` 用小写下划线。

> 例: 已有 `0001_initial_schema`,下一个加 `add_articles_word_count`,则文件名 `0002_add_articles_word_count.up.sql`。

### 2. 写 up.sql

约定:
- 一份 .up.sql 只做一件事(一张表 / 一组紧密相关的字段)
- 不要在同一个 up.sql 里 DROP + CREATE 同名对象
- 用 `IF NOT EXISTS` 不行(MySQL ALTER 不支持),改用条件判断 SQL 或迁移前手动核查
- 字符集统一 `utf8mb4` / `utf8mb4_unicode_ci`
- 主键统一 `BIGINT UNSIGNED NOT NULL AUTO_INCREMENT`

### 3. 写 down.sql

要能从 up 后的状态准确回退到 up 前。例如 up 是 `ALTER TABLE x ADD COLUMN y`,down 就是 `ALTER TABLE x DROP COLUMN y`。

**严格要求**:`down` 必须能跑过(空操作也行,但不能报错)。CI 会跑 up → down → up 闭环验证。

### 4. 自测

```powershell
# Windows 开发机本地跑(假设已有一个测试库)
cd E:\yxj_geo\geo_system\server
go run ./cmd/geoctl migrate up        # Phase 2 接入
go run ./cmd/geoctl migrate down 1
go run ./cmd/geoctl migrate up
```

确认无 dirty 状态后 commit。

## 三、dirty migration 处理

`golang-migrate` 在某一步 migration 跑到一半失败时会把 `schema_migrations.dirty=1` 置上,后续 `up` 会拒绝执行。

排查:
1. 进 MySQL 看 `schema_migrations` 表的版本和 dirty 标记
2. 手动修复数据/schema 到该 version 应该的状态
3. `geoctl migrate force <version>` 清掉 dirty(Phase 2 接入;当前可手 SQL `UPDATE schema_migrations SET dirty=0`)
4. 重启 server,AutoMigrate 会从该版本继续往后跑

## 四、生产环境升级安全约束

1. **大表加列要带 default**:MySQL 5.7 在加列时如不指定 default 会全表 rewrite,锁表数小时
2. **加索引前评估**:超过 100w 行的表加索引必须用 `ALTER TABLE ... ALGORITHM=INPLACE, LOCK=NONE`,否则锁表
3. **DROP 列谨慎**:发布前确认没有代码引用该列(grep 整个 server/internal)
4. **每次升级前**:`mysqldump` 备份;由部署脚本 `upgrade.sh`(Phase 2) 自动做

## 五、字段命名约定

| 类型 | 命名 | 示例 |
|---|---|---|
| 主键 | id | BIGINT UNSIGNED |
| 租户隔离 | tenant_id | BIGINT UNSIGNED |
| 状态 | status | TINYINT(1) 1=active 0=else |
| 时间戳 | created_at / updated_at / deleted_at | TIMESTAMP |
| 软删 | deleted_at | TIMESTAMP NULL |
| 加密 | xxx_cipher | TEXT / MEDIUMTEXT |
| JSON | xxx (或 xxx_payload) | JSON |
| 外键引用 | xxx_id | BIGINT UNSIGNED |
| 平台代码 | platform_code | VARCHAR(40) |

## 六、与软删的 UNIQUE 索引

注意 `organizations.uk_name_alive` 和 `users.uk_tenant_username_alive` 都把 `deleted_at` 纳入 UK。原因:MySQL 唯一索引里 NULL 不参与重复判定,因此"未删除的同名"仍能去重,但软删之后再创建同名记录不冲突。

如果新加的表也有"软删后允许重名"的需求,沿用此模式。
