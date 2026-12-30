# 元序界 GEO geo_system · 架构总览

> 本文档对应 Phase 1 骨架。Phase 2 引入文章生成 / 知识库 RAG / 多平台发布器后会再补充。

## 一、设计目标

旧版 `yuanxujie-geo` 三段式（Go + Python Worker + Vue）在生产中暴露了：
- 语言混杂（Go ↔ Python AES-GCM key 互通脆弱）
- 文档与代码 sprint 进度脱节
- 仪表盘硬编码 mock 数据
- 多张数据表 SQL 风格不一致

新版 `geo_system` 的核心约束：
- **完全 Go 单 binary**：admin / portal 两个 Vue3 SPA 通过 `go:embed` 嵌入 binary，部署只发一个可执行文件 + 一个 tar.gz。
- **首次部署有安装向导**：浏览器开 `/admin/` → 引导填 DB / Redis / 超管账号 → 自动跑 migrate → 写 `configs/config.yaml` 与 `configs/install.lock` → 进程自重启加载完整模式。
- **强类型数据迁移**：`golang-migrate` + `embed.FS` 把 SQL 编进 binary，启动期自动 `migrate up`；运维需要 `geoctl migrate {status, force, down}` 兜底。
- **数据真实**：不写硬编码统计，仪表盘聚合查 DB 真实数字。

## 二、服务拓扑

```
                ┌──────────────────────────────────┐
                │   geo-server  (单 binary)         │
                │                                  │
   浏览器 ─────► │  GET /admin/*   (embed SPA)      │
   浏览器 ─────► │  GET /portal/*  (embed SPA)      │
                │                                  │
   API 调用 ──► │  /api/v1/install/*   未装态       │
                │  /api/v1/public/*    登录/登出     │
                │  /api/v1/admin/*     超管(JWT)    │
                │  /api/v1/portal/*    企业(JWT)    │
                │                                  │
                │            │                     │
                └────────────┼─────────────────────┘
                             │
              ┌──────────────┼──────────────┐
              ▼              ▼              ▼
           MySQL          Redis        chromem 文件
        (15 张表)       (session    (storage/vectors/
                       / 黑名单)        Phase 2 接入)
                             │
                             ▼
                     LLM Provider (HTTPS)
                  DeepSeek / 通义 / 智谱 / ...
                    (OpenAI 兼容 / 按需走代理)
```

## 三、目录结构

```
geo_system/
├── server/                            Go 后端
│   ├── cmd/
│   │   ├── geo-server/main.go         双模式入口
│   │   │   ├── admin-web/dist/        go:embed (CI 产物)
│   │   │   └── portal-web/dist/       go:embed (CI 产物)
│   │   └── geoctl/main.go             运维 CLI
│   ├── internal/
│   │   ├── app/                       gin 路由总装 + 中间件
│   │   │   ├── handlers/              http handler
│   │   │   ├── middleware/            auth / cors / recovery / log
│   │   │   ├── app.go                 已装态完整服务
│   │   │   ├── install_app.go         未装态安装服务
│   │   │   └── spa.go                 SPA embed 路由
│   │   ├── config/                    yaml 配置 + 默认值
│   │   ├── domain/
│   │   │   ├── install/               安装向导
│   │   │   ├── auth/                  登录 / 登出 / JWT 签发
│   │   │   ├── user/                  用户三角色
│   │   │   ├── tenant/                组织/企业(租户)
│   │   │   ├── apiprovider/           LLM provider 管理
│   │   │   ├── llm/                   LLM 业务层(SSE 心跳/超时)
│   │   │   └── prompt/                提示词模板
│   │   ├── infra/
│   │   │   ├── db/                    gorm + migrations(embed)
│   │   │   ├── redis/
│   │   │   ├── llm/                   OpenAI 兼容 HTTP client
│   │   │   ├── vector/                Phase 2: chromem-go
│   │   │   └── browser/               Phase 2: go-rod
│   │   └── pkg/
│   │       ├── crypto/                AES-256-GCM
│   │       ├── jwt/                   JWT 签发/校验
│   │       ├── logger/                zap + lumberjack
│   │       └── version/               ldflags 注入
│   ├── configs/config.example.yaml
│   ├── go.mod
│   └── deploy.ps1                     打包脚本
├── admin-web/                         超管 SPA (Vue3 + AntdV + UnoCSS)
├── portal-web/                        企业 SPA (Vue3 + AntdV + UnoCSS)
├── docs/                              本目录
└── README.md
```

## 四、核心设计决策

### DP1 · 双模式启动 + install.lock

`cmd/geo-server/main.go:isInstalled()` 检测 `configs/install.lock`：
- **未装态**：runInstallMode → 仅挂 `/api/v1/install/*` + SPA。`config.Load()` 走默认值。
- **已装态**：runFullMode → 连 DB/Redis → AutoMigrate → 装所有业务路由。

安装成功的 handler 把响应写完后 `go svc.TriggerComplete()` 异步触发 main 端 `selfRestart`，进程映像被替换（Linux `syscall.Exec` 同 PID；Windows 启子进程 + 自身退出）。

### DP2 · 三角色 + 多租户

```
super_admin  (tenant_id=0)  → /api/v1/admin/*
org_admin    (tenant_id>0)  ┐
                            ├→ /api/v1/portal/*
org_user     (tenant_id>0)  ┘
```

- 业务表（除 organizations 自身）都带 `tenant_id BIGINT NOT NULL`
- handler 强制锁 caller 的 tenant：portal create 路径会用 `claims.TenantID` 覆盖请求里的 tenant_id
- super_admin 可跨租户操作（admin 路由）

### DP3 · JWT + HttpOnly Cookie

- 两个 Cookie：`geo_admin_token`、`geo_portal_token`，互不影响
- 登出把 token 加进 Redis 黑名单直到原 TTL 过期
- HS256 + Issuer 校验 + Method whitelist

### DP4 · Provider 选择优先级

`apiprovider.SelectActive(tenantID, kind)`：
1. 先查 `tenant_id=<caller>` 的 enabled provider（按 priority asc）
2. 没有则 fallback 到 `tenant_id=0` 的平台默认池

api_key 用 AES-256-GCM 加密存 `api_key_cipher`，master_key 在 `configs/config.yaml`（权限 600）。

### DP5 · 单 binary + 双 SPA embed

```go
//go:embed admin-web/dist
var adminFS embed.FS

//go:embed portal-web/dist
var portalFS embed.FS
```

`spa.go` 用 `fs.ReadFile` + 手写 content-type 提供静态文件，未命中时 fallback 到 `index.html`（SPA history mode）。

## 五、数据库 Schema (15 张表)

按业务域分组：

| 域 | 表 |
|---|---|
| 平台运营 | `setup_state` `system_settings` `admin_audit_logs` |
| 租户/用户 | `organizations` `users` `user_login_history` |
| AI / 提示词 | `api_providers` `prompt_templates` |
| 知识库 / 关键词 | `knowledge_items` `knowledge_chunks` `keyword_groups` `keyword_dictionary` |
| 文章 / 发布 | `batch_tasks` `articles` `platform_accounts` `publish_records` |

具体字段见 `server/internal/infra/db/migrations/0001_initial_schema.up.sql`。

## 六、当前状态 vs 未来计划

**Phase 1 已完成**：
- ✅ 双模式启动 + 安装向导
- ✅ 三角色 + JWT + Cookie + 黑名单
- ✅ Organization / User / Provider / Prompt CRUD（API + 部分 UI）
- ✅ LLM OpenAI 兼容 client（同步 + SSE 流式 + UA 伪装）
- ✅ admin-web / portal-web 双 SPA embed

**Phase 2 待做**：
- ⬜ 知识库 + chromem-go 向量库 + RAG 检索
- ⬜ 文章生成 pipeline（SSE 流式输出）
- ⬜ 多平台发布器（go-rod + 4 个平台适配器：百家号 / 头条号 / 知乎 / 微信公众号）
- ⬜ 仪表盘真实数据聚合
- ⬜ geoctl 完整子命令（migrate up/down/status/force、reset-password）

发布器接入规范见 [platform-publisher-spec.md](./platform-publisher-spec.md)。
