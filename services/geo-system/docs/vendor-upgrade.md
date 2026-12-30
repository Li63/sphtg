# 供应商源码升级操作手册

## 固定约定

- 正式仓库：`/Users/mac/work/geo_system`
- 升级临时区：`/Users/mac/work/geo_system-vendor-work`
- 供应商原始分支：`vendor/main`
- 供应商原始基线：`vendor-baseline`（提交 `4ebe7e3`）
- 正式分支：`master`
- 升级分支：`update/vendor-<版本>`

供应商源码包不得解压或同步到正式仓库。脚本只在独立 worktree 中完整同步供应商源码，并且永远不会自动合并回 `master`。

## 收到升级包后

先确认正式仓库没有未提交文件：

```bash
cd /Users/mac/work/geo_system
git status --short
```

然后执行：

```bash
./scripts/vendor-update.sh \
  --version 2026.08 \
  --package /Users/mac/Downloads/geo-system-2026.08.zip
```

版本号只能包含字母、数字、点、下划线和连字符。压缩包支持 `.zip`、`.tar`、`.tar.gz` 和 `.tgz`。

脚本会：

1. 将原始包保存到 `packages/<版本>/original/` 并生成 SHA-256。
2. 安全解压并定位唯一一个同时包含 `server`、`admin-web`、`agent-web`、`portal-web` 的项目目录。
3. 将它同步到 `vendor/main` worktree，提交并建立 `vendor-<版本>` 标签。
4. 从 `master` 创建 `update/vendor-<版本>` 并合并供应商更新。
5. 执行 Go 测试、三个前端构建、嵌入资源清单和 Compose 配置检查。
6. 将报告写入 `/Users/mac/work/geo_system-vendor-work/reports/<版本>/`。

## 冲突处理

发生冲突时脚本会停止，且不会修改 `master`。冲突现场保留在：

```text
/Users/mac/work/geo_system-vendor-work/worktrees/update-<版本>/
```

查看冲突：

```bash
git -C /Users/mac/work/geo_system-vendor-work/worktrees/update-<版本> status
cat /Users/mac/work/geo_system-vendor-work/reports/<版本>/conflicts.txt
```

解决每个冲突后：

```bash
git -C /Users/mac/work/geo_system-vendor-work/worktrees/update-<版本> add <文件>
git -C /Users/mac/work/geo_system-vendor-work/worktrees/update-<版本> commit
```

必须同时保留供应商新增行为和本地二开行为，不能直接使用 `--ours` 或 `--theirs` 批量覆盖。

## 手工复验

```bash
cd /Users/mac/work/geo_system-vendor-work/worktrees/update-<版本>/geo_system/server
go test ./...

for app in admin-web agent-web portal-web; do
  cd /Users/mac/work/geo_system-vendor-work/worktrees/update-<版本>/geo_system/$app
  npm ci
  npm run build
done

cd /Users/mac/work/geo_system-vendor-work/worktrees/update-<版本>/geo_system
docker compose config --quiet
docker compose up -d --build
docker compose ps
curl -fsS http://localhost:8080/
```

数据库迁移必须先在生产备份的测试副本上演练。启动测试可能依赖本机 Docker、数据库和端口状态，因此不由导入脚本自动执行。

## 进入正式分支

确认升级报告、业务回归和数据库演练全部通过后，才允许执行：

```bash
cd /Users/mac/work/geo_system
git merge --no-ff update/vendor-<版本>
```

合并前创建数据库备份并记录当前正式提交。发布后如需回滚，部署上一正式提交和对应数据库备份；不要删除供应商标签、原始包及升级报告。

## 受管范围

`scripts/vendor-managed-paths.txt` 定义供应商管理的项目根，目前仅为 `geo_system/`。`account-console/`、`contracts/`、`deploy/` 等根目录下的独立二开项目不参与供应商同步。

`scripts/vendor-excludes.txt` 排除运行数据、密钥、本地配置、依赖缓存和生成产物。调整排除规则时必须先在测试包上运行 `scripts/test-vendor-update.sh`。
