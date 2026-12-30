# GEO 账号能力统一部署

这个目录把 `account-console`、`selfmedia-service` 和 `metric-runner` 作为一套账号能力平台启动。使用人只访问控制台；控制台使用自己数据库里的组织、账号、任务和规则调用两个工具，不需要理解或直接调用工具端口。

## 一分钟启动

```bash
cd /Users/mac/work/geo_system/deploy/account-platform
cp .env.example .env
# 编辑 .env，把所有 replace-with-* 替换为互不相同的随机值
docker compose --env-file .env up -d --build
docker compose ps
```

浏览器打开 `http://127.0.0.1:8090`，使用 `.env` 中的 `CONSOLE_BOOTSTRAP_EMAIL` 和 `CONSOLE_BOOTSTRAP_PASSWORD` 登录。只有 Nginx 的这个地址会映射到宿主机；控制台应用、两个工具 API、执行器、Postgres、Redis 和 MinIO 都不公开端口。Nginx 同时转发普通 HTTP、OpenAPI 和远程登录 WebSocket。

如果 8090 已被占用，只改 `.env` 中的 `ACCOUNT_CONSOLE_PORT`，例如改成 `8091`。

`.env.example` 默认开启 Sandbox 演示，因此没有任何真实平台注册账号也能直接完成发文和 AI 问答闭环。正式环境必须将 `CONSOLE_DEMO_MODE=false`，并完成专用测试账号验收后再启用真实平台。

## 页面操作实际做了什么

1. 使用人在控制台维护账号、平台和任务；这些是长期业务数据，写入 `console-postgres`。
2. 发起“铺矩阵”操作时，控制台读取已保存的自媒体账号，签发短时 service JWT 和一次性凭据 grant，然后调用 `selfmedia-tool`。工具领取一次凭据并交给执行器，进度和结果通过 HMAC 签名回调给控制台。
3. 发起“测效果”操作时，控制台以同样方式调用 `metric-tool`；工具让浏览器执行器登录目标 AI 平台、提问、取得回答并分析，再将结果回调给控制台。
4. 页面展示的是控制台数据库里的任务状态和结果，不是两个工具各自维护的另一份账号数据。

```text
浏览器 -> edge-nginx:8080 -> account-console:8080
                                  |-- 持久化 -> Postgres / console Redis / MinIO
account-worker -- durable queue --|-- JWT + 一次性凭据 -> selfmedia-tool -> selfmedia-executor
                                  `-- JWT + 一次性凭据 -> metric-tool    -> metric-executor

selfmedia-tool / metric-tool -- HMAC 结果回调 --> account-console
```

当前 Compose 使用两个项目自带的 mock 执行器，因此可以完整演示页面、鉴权、任务编排与结果回写，但不会真正登录外部自媒体或 AI 平台。接入真实平台时只替换执行器实现或镜像，控制台和工具 API 的调用关系不变。

## 数据归属和重启影响

| 组件 | 保存内容 | 是否持久化 |
| --- | --- | --- |
| `console-postgres` | 用户、权限、账号、任务、执行记录、规则 | 是 |
| `console-redis` | 控制台会话和队列状态 | 是 |
| `console-minio` | 截图、附件、证据文件 | 是 |
| `selfmedia-redis` | 发文执行短期状态、幂等键、临时票据 | 否，容器重建即清空 |
| `metric-redis` | 问答执行短期状态、幂等键、临时票据 | 否，容器重建即清空 |

两个工具不连接业务数据库，也不持有 MinIO 管理密钥。账号凭据只在控制台加密保存，执行时通过一次性 grant 领取。

工具的回调、凭据领取和证据上传均使用精确主机白名单：控制通道只允许 `account-console`，证据通道只允许 `console-minio`；Compose 未宽泛开放任意私网 URL。

停止服务不会删除控制台业务数据：

```bash
docker compose down
```

只有明确要清空账号、任务和文件时才使用下面的命令：

```bash
docker compose down -v
```

## 鉴权与回调对应关系

这些值已经在 `compose.yaml` 中由同一个 `.env` 变量同时注入双方，不能拆成两个不同值：

| `.env` 变量 | 发送方 | 校验方 | 用途 |
| --- | --- | --- | --- |
| `SELFMEDIA_JWT_SECRET` | 控制台 | 自媒体工具 | 工具 API service JWT |
| `METRIC_JWT_SECRET` | 控制台 | 效果工具 | 工具 API service JWT |
| `SELFMEDIA_HMAC_SECRET` | 自媒体工具 | 控制台 | 执行结果回调验签 |
| `METRIC_HMAC_SECRET` | 效果工具 | 控制台 | 执行结果回调验签 |
| `ACCOUNT_INTERNAL_SERVICE_TOKEN` | 工具 | 控制台 | 内部凭据通道预留服务级鉴权 |

容器之间固定使用 `http://account-console:8080` 作为凭据领取和结果回调主机。不要把它改成 `127.0.0.1`；容器里的 `127.0.0.1` 只代表容器自己。

## 网络隔离

| 网络 | 可加入的组件 | 作用 |
| --- | --- | --- |
| `edge` | Nginx、控制台 | 由 Nginx 提供唯一宿主机 8090 入口 |
| `console-data` | 控制台和三个持久化组件 | 业务数据访问 |
| `tool-control` | 控制台和两个工具 API | 内部 API、凭据领取、回调 |
| `artifact` | MinIO 和两个工具 API | 内部附件/证据传输 |
| `selfmedia-runtime` | 自媒体工具、临时 Redis、执行器 | 发文运行时隔离 |
| `metric-runtime` | 效果工具、临时 Redis、执行器 | 问答运行时隔离 |
| `executor-egress` | 两个执行器 | 为未来真实平台访问预留外网出口 |

## 运维命令

```bash
# 查看所有组件健康状态
docker compose ps

# 查看控制台和工具日志
docker compose logs -f edge-nginx account-console account-worker selfmedia-tool metric-tool

# 重新构建并启动单个组件
docker compose up -d --build account-console

# 先校验最终配置，不启动容器
docker compose --env-file .env config --quiet
```

部署到 HTTPS 域名后，把 `CONSOLE_COOKIE_SECURE` 改为 `true`。正式环境还应把 mock 执行器替换为真实执行器，并让 `executor-egress` 经过企业代理或出口白名单。
