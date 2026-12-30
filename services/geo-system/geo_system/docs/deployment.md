# 部署手册

## 一、适用环境

| 项 | 推荐 / 最低 |
|---|---|
| OS | OpenCloudOS 9 / CentOS 7-9 / Rocky 8-9 / Ubuntu 20.04+ / Debian 11+ |
| CPU | 2 核(最低 1 核) |
| 内存 | 2GB(最低 1GB) |
| 磁盘 | 30GB(数据 + 上传 + 日志 + chromium) |
| MySQL | 5.7+ / 8.0+(8.0 兼容性最好) |
| Redis | 6.0+ |
| Chromium | Phase 2 才用到 |

不依赖 Docker。binary 自带前端 SPA,只需一个可执行文件 + MySQL + Redis。

## 二、打包(开发机)

在 Windows 开发机上:

```powershell
cd E:\yxj_geo\geo_system\server
.\deploy.ps1 -Version 0.1.0 -Tag v0.1.0
```

产物:`server\geo-system-release-YYYYMMDD.tar.gz`。同一天多次打包时,第二个开始依次为 `geo-system-release-YYYYMMDD-2.tar.gz`、`geo-system-release-YYYYMMDD-3.tar.gz`。

参数:
- `-OS`:默认 `linux`,目标系统(linux / windows / darwin)
- `-Arch`:默认 `amd64`(amd64 / arm64)
- `-SkipFrontend`:跳过 SPA build(用已有 dist 调试 Go 代码)
- `-KeepBinary`:打完包不删开发目录下的 binary

## 三、首次部署

```bash
# 1. 上传
scp geo-system-release-YYYYMMDD.tar.gz root@<server>:/tmp/

# 2. 解压
mkdir -p /www/geo && cd /www/geo
tar -xzf /tmp/geo-system-release-YYYYMMDD.tar.gz

# 3. 启动(用默认配置,DB/Redis/admin 都从浏览器向导填)
./start.sh

# 4. 浏览器开 http://<server-ip>:8200/admin/
#    引导:DB 配置 → Redis 配置 → 站点信息 → 超管账号 → 确认
#    完成后服务自动重启,你可以再访问 /admin/ 用刚创建的账号登录
```

`start.sh` 把进程放后台,日志在 `geo-server.log`,PID 在 `geo-server.pid`。

### 企业服务期企微群提醒（中心平台可选）

在中心平台的 `geo-server` 进程环境里设置 `GEO_ENTERPRISE_EXPIRY_WECOM_WEBHOOK`，值为企业微信群机器人的完整 HTTPS Webhook 地址。留空即可关闭。修改后需重启中心服务。独立部署节点不注册该任务。

通过服务管理器的密钥配置或权限为 `0600` 的环境文件注入地址。使用 Compose 时，`geo_system/docker-compose.yml` 会把同名环境变量传给后端，可用 `--env-file configs/enterprise-expiry.env` 指定文件。文件只需一行 `GEO_ENTERPRISE_EXPIRY_WECOM_WEBHOOK=<机器人地址>`。请勿将真实地址写入仓库、镜像或日志。开发和测试环境默认留空。

每天北京时间 10:30，中心按「企业管理」的最新服务期汇总仍启用、未迁出的直属企业。覆盖到期前 10 个自然日至到期当天，跳过已过期、永久有效和已删除的记录。无符合条件的企业时不推送。超长清单按企业完整分条，依次标注分条序号和总条数。

数据库迁移 `0241` 新增 `enterprise_expiry_reminders`。排查时按北京时间日期查询各条结果，不需要查看机器人密钥或消息正文。

```sql
SELECT reminder_day, part_no, status, attempts, last_error, updated_at
FROM enterprise_expiry_reminders
ORDER BY reminder_day DESC, part_no ASC
LIMIT 50;
```

- `sent` 表示企微已确认接收，`failed` 表示明确拒收。遇到系统繁忙或限流，等待一分钟后最多重试一次。
- `unknown` 表示发送中或回执不明确。进程中断或响应丢失后不会自动重发，请在群中核实。
- `pending` 表示尚未开始发送。10:35 至 10:55 每五分钟检查一次，仅接续当天已生成且至少两分钟没有进展的清单。如果 10:30 服务未运行而没有生成清单，当天不会补建。

## 四、Nginx 反代(生产建议)

geo-server 默认监听 `127.0.0.1:8200`(由 `configs/config.yaml` 的 `server.addr` 控制)。生产环境用 Nginx 套 HTTPS 反代:

```nginx
upstream geo_server {
    server 127.0.0.1:8200;
}

server {
    listen 443 ssl http2;
    server_name geo.example.com;

    ssl_certificate     /etc/nginx/ssl/geo.crt;
    ssl_certificate_key /etc/nginx/ssl/geo.key;

    location / {
        proxy_pass http://geo_server;
        proxy_http_version 1.1;
        proxy_set_header Host $host;
        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;

        # SSE 流式输出
        proxy_buffering off;
        proxy_read_timeout 300s;
    }
}
```

宝塔/1Panel 反代界面里把这几个 header 透传开关打开即可。

## 五、systemd 持久化(可选)

```ini
# /etc/systemd/system/geo-server.service
[Unit]
Description=geo-server (元序界 GEO)
After=network.target mysql.service redis.service

[Service]
Type=simple
WorkingDirectory=/www/geo
ExecStart=/www/geo/geo-server --config configs/config.yaml
Restart=on-failure
RestartSec=5

[Install]
WantedBy=multi-user.target
```

```bash
systemctl daemon-reload
systemctl enable --now geo-server
```

## 六、目录权限

```
/www/geo/
├── geo-server               755
├── geoctl                   755
├── start.sh / stop.sh       755
├── configs/
│   ├── config.yaml          600(含 master_key,务必锁权限)
│   └── install.lock         600
└── storage/                 755
    ├── logs/                755
    ├── uploads/             755
    ├── vectors/             755
    └── tmp/                 755
```

## 七、升级

> Phase 1 暂不提供 upgrade.sh,采取手动方式。Phase 2 会补完整脚本与 rollback。

手动升级流程:
```bash
# 1. mysqldump 备份
mysqldump -u root -p yuanxujie_geo | gzip > /backup/geo-$(date +%F).sql.gz

# 2. 停服
cd /www/geo
./stop.sh

# 3. 拉新包(保留 configs/ 与 storage/)
mv geo-server geo-server.old
tar -xzf /tmp/geo-system-release-YYYYMMDD.tar.gz --exclude=configs --exclude=storage --overwrite

# 4. 启动(AutoMigrate 会自动跑 pending migration)
./start.sh

# 5. 验证
curl http://127.0.0.1:8200/api/v1/health
curl http://127.0.0.1:8200/api/v1/version
```

回滚:
```bash
./stop.sh
mv geo-server.old geo-server
./start.sh
# 如果新版有 schema 变更,需手动 down migration
```

## 八、健康监控

监控关键 endpoint:
- `GET /api/v1/health` → `{"status":"ok"}` 或 `{"status":"ok","mode":"install"}`
- `GET /api/v1/version` → 当前 binary 版本

如果 `/api/v1/health` 返回 `mode: install`,说明 install.lock 丢失,server 退回向导模式 —— 立即排查(可能 configs/ 被误删)。
