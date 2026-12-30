# Codex 多会话开发

写代码的会话使用独立 worktree。新会话在主 checkout 中首次尝试写入时，guard 会创建 `codex/task-<会话编号>` 分支及同级 `.geo_system-worktrees/` 目录，拒绝原操作，并返回新路径。将后续命令的工作目录设为该路径后重试。桌面端可直接选择托管 worktree；托管 worktree 的 detached HEAD 也受写锁保护。

安装一次全局 guard（在本仓库任意 worktree 中执行）：

```bash
bash scripts/install-codex-guards.sh
```

安装命令保留其他全局配置并为发生变化的文件建立带时间戳的备份。然后在 Codex 中使用 `/hooks` 审查并信任新定义。更新 hook 定义后须重新信任。项目脚本会在合并到主 checkout 后自动成为全局 dispatcher 的最新策略；在此之前使用安装时的副本。

运行环境由一个 worktree 持有：

```bash
scripts/dev-runtime.sh status
scripts/dev-runtime.sh compose geo -- up -d
scripts/dev-runtime.sh compose geo-live -- restart geo-server
scripts/dev-runtime.sh compose geo -- down
scripts/dev-runtime.sh exclusive -- docker build -t geo-pybrowser:dev geo_system/pybrowser
```

`geo` 与 `geo-live` 共享一个运行族。`console`、`platform` 是另外两个目标，所有目标共用一把锁。`down` 不允许 `-v`，且仅在受管容器全部消失后释放锁。`exclusive` 与完整栈互斥；后台容器会保留锁，需由原持有工作树通过 `exclusive -- docker stop/rm ...` 清理。

## 工作日磁盘维护

主 checkout 集成脚本后，先运行 `python3 scripts/disk_maintenance.py --dry-run` 查看候选，再运行 `python3 scripts/disk_maintenance.py --apply` 清理。`python3 scripts/install_disk_maintenance.py` 安装用户级 launchd 任务，按本机时区周一至周五 11:00 执行；本机应保持 Asia/Shanghai 时区。报告保存在 `~/Library/Logs/geo-system-disk-maintenance/`，仅保留最近 30 天。

脚本只删除停止超过 7 天的容器、超过 7 天且未被任何容器引用的镜像，以及超过 7 天的可回收构建缓存。容器删除不带 `-v`，Docker 卷、Codex 工作树、会话、Git pack 和运行时锁均只报告、不删除。主机剩余空间低于 40 GiB 且 Go 缓存超过 5 GiB 时，最多每 7 天清理一次 Go 构建缓存；剩余空间低于 10 GiB 时可提前清理。`dev-runtime.sh maintenance` 只允许这些固定清理命令，并沿用运行时操作互斥锁；已有栈的持有者不是当前 checkout 时跳过 Docker 清理，不释放其锁。

安装前已经启动的 Compose 项目没有锁。先查看 `status`，再由将要维护它的工作树执行 `scripts/dev-runtime.sh adopt geo`（或对应目标）。`adopt` 只接受恰好一个目标的现存容器。如果进程异常退出，先确认容器状态，再执行 `scripts/dev-runtime.sh release-stale`；有受管容器时此命令会拒绝解锁。

会话异常结束留下的工作树写锁，可以进入该工作树执行 `scripts/codex-guards.sh release-stale`，输入显示的原会话 ID 才会释放。正常 `SessionEnd` 会自动清理其持有的全部工作树写锁，不会停止容器或删除文件。

这些 hook 对 Codex 工具调用提供防误操作约束；独立终端命令和部分专用工具调用不经过相同的拦截路径。不要把它们当成操作系统权限控制。
