# GEO 平台 · 项目结构与二次开发技术指南

> 适用对象：拿到本项目（`geo_system`）完整源码、准备自行二次开发的研发团队。
> 本文由对真实代码的逐子系统勘探 + 对照代码证伪式校验生成，力求与代码一致；如有出入以代码为准。

## 目录

1. [项目定位与整体架构](#1-项目定位与整体架构)
2. [技术栈与第三方依赖](#2-技术栈与第三方依赖)
3. [仓库目录结构总览](#3-仓库目录结构总览)
4. [后端分层架构与请求生命周期](#4-后端分层架构与请求生命周期)
5. [领域模块全景（Domain Catalog）](#5-领域模块全景DomainCatalog)
6. [基础设施层与公共包](#6-基础设施层与公共包)
7. [数据库设计与迁移管理](#7-数据库设计与迁移管理)
8. [鉴权、多租户与中心/节点/代理联邦](#8-鉴权多租户与中心节点代理联邦)
9. [配置、安装向导与启动流程](#9-配置安装向导与启动流程)
10. [前端架构（三套 SPA）](#10-前端架构三套SPA)
11. [内容生成子系统（LLM / 文章 / 图片 / 知识库）](#11-内容生成子系统LLM文章图片知识库)
12. [自媒体浏览器发布器子系统](#12-自媒体浏览器发布器子系统)
13. [计费、钱包、支付与分账子系统](#13-计费钱包支付与分账子系统)
14. [构建、打包、部署与节点分发](#14-构建打包部署与节点分发)
15. [二次开发实操手册（Cookbook）](#15-二次开发实操手册Cookbook)
16. [必须遵守的不变量与避坑清单](#16-必须遵守的不变量与避坑清单)
17. [附录：CLI 工具、环境变量与常见问题](#17-附录CLI工具环境变量与常见问题)

---
## 1. 项目定位与整体架构

### 1.1 项目定位

本项目是一套面向 **GEO（Generative Engine Optimization，生成式引擎优化）/ 内容营销** 的多租户 SaaS 平台。它把"内容生产 → 多渠道分发 → 效果评测 → 商业化分销"串成一条闭环流水线，让企业能够围绕自身真实业务持续产出文章、AI 官网、配图，并自动投放到媒体广场与各大自媒体平台，再用 AI 测评回收"在主流大模型里被检索/被引用"的可见度数据。

从工程形态上看，它有三条贯穿始终的主线特征，这也是阅读全部源码前必须先建立的认知：

| 特征 | 说明 | 对二开的含义 |
| --- | --- | --- |
| **全 Go 单 binary** | 后端是基于 gin 的单体应用，编译为一个可执行文件 `geo-server`；启动时按 `configs/install.lock` 是否存在自动切换"安装向导模式 / 完整业务模式"。 | 部署即拷贝一个二进制 + 一份 `config.yaml`，无需额外 web 服务器托管前端。 |
| **内嵌三套 Vue SPA** | `admin-web`（超管）、`portal-web`（企业）、`agent-web`（代理）三套前端用 `//go:embed` 嵌入二进制，由 `spa.go` 按 history-fallback 策略挂载到 `/admin`、`/portal`、`/agent`。 | 前后端同一进程发布，无 CORS、无反代分离；改前端要重新构建 dist 再编进二进制。 |
| **中心 + 私有化节点 + 代理分销的联邦部署** | 同一份代码有"中心 / 节点"双形态（`isNode` 在编译期 ldflags 或 config 固化），中心托管全部数据与供应商密钥，节点是某代理的私有化部署，经 `X-Node-License` 联邦回中心履约 AI/媒体调用与计费。 | 任何中心专属能力都必须 `if !isNode {}` 包裹做后端硬门禁；密钥与底价永不下发节点。 |

> 一句话定位：**白标可分销的 GEO 内容营销中台**——既能作为中心平台直营，也能签发 license 让代理在自己的服务器上私有化部署一个"看起来是自己品牌"的节点，而算力、密钥、计费始终回中心结算。

### 1.2 运行拓扑

下图给出一次完整请求会触及的全部组件。中心与节点共用同一套二进制，区别只在 `isNode` 裁剪与是否持有联邦 `FedClient`。

```
                            ┌──────────────────────────────────────────────┐
                            │  浏览器 (同一浏览器可同时持三套独立会话 cookie)   │
                            │  geo_admin_token / geo_portal_token / geo_agent_token │
                            └───────┬──────────────┬───────────────┬─────────┘
                                    │ /admin SPA   │ /portal SPA   │ /agent SPA
                                    ▼              ▼               ▼
        ╔════════════════════════════════════════════════════════════════════╗
        ║          geo-server  (单 Go binary, gin, 默认中心 :8200)            ║
        ║                                                                    ║
        ║  全局中间件链:  Recovery → RequestLog → CORS → SiteHost            ║
        ║  路由分组:  /install  /public  /admin  /portal  /agent  /node      ║
        ║  go:embed:  admin-web/dist · portal-web/dist · agent-web/dist      ║
        ║                                                                    ║
        ║  ~60 个 domain service (DI 装配) + 后台 loop/cron                   ║
        ║   · generation.Worker (消费 Redis 队列, 文章/图片异步生成)          ║
        ║   · batchPublish / selfmedia / mediaSquare 对账 loop               ║
        ║   · scheduler (自动任务 + 夜间媒体同步 + 充值 sweep)                ║
        ╚══╤═══════════╤═══════════╤═══════════╤════════════╤════════════╤════╝
           │           │           │           │            │            │
           ▼           ▼           ▼           ▼            ▼            ▼
   ┌───────────┐ ┌──────────┐ ┌──────────┐ ┌─────────┐ ┌──────────┐ ┌──────────────┐
   │  MySQL    │ │  Redis   │ │ 向量库   │ │  LLM /  │ │ go-rod   │ │  外部对接     │
   │ (utf8mb4) │ │ 队列/黑  │ │(RAG 检索 │ │embedding│ │ 无头     │ │  媒体广场     │
   │ 业务+租户 │ │ 名单/限流│ │ 知识库/  │ │ 供应商  │ │ Chromium │ │ (meiti 采购网)│
   │ + 迁移版本│ │ /会话票  │ │ 智能选图)│ │ 中心 key│ │ 自媒体   │ │ + 微信公众号  │
   └───────────┘ └──────────┘ └──────────┘ └────┬────┘ │ 发文/    │ │ + 支付回调    │
                                                 │      │ AI 测评  │ └──────────────┘
                                                 │      └────┬─────┘
                                                 │           │ 代理 IP 池 (共享/独享)
                                                 │           ▼
                                                 │   各大自媒体平台 / 各 LLM 网页端
                                                 │   (百家号/搜狐/知乎/头条/B站/CSDN…)
                                                 │
   ═══════════════════ 联邦边界 (X-Node-License) ═══════════════════════════════
                                                 │
        ╔════════════════════════════════════════▼═══════════════════════════╗
        ║   geo-server (节点形态, isNode=true, 默认 :8300, 不挂 /agent)        ║
        ║   · FedClient → 中心 /api/v1/node/*  (带 X-Node-License)             ║
        ║   · AI/媒体调用实时代理回中心, 用中心 key 履约 (密钥从不落地节点)     ║
        ║   · 计费回中心按 refType=node{licenseID}:{action} 幂等扣预扣池        ║
        ║   · 本地仅存企业业务数据, 加价/分销在本地叠加                         ║
        ╚════════════════════════════════════════════════════════════════════╝
```

拓扑要点说明：

- **中心 ↔ MySQL / Redis / 向量库**：中心连完整三件存储；MySQL 承载业务与租户表（DSN 强制 `charset=utf8mb4&collation=utf8mb4_unicode_ci`，否则写中文报 `Error 1366`），Redis 兼任异步队列、JWT 黑名单、限流窗口、一次性 ticket，向量库支撑知识库 RAG 与图库智能选图。
- **中心 ↔ LLM / embedding 供应商**：供应商 key 只存中心，用安装时生成的 `masterKey`（AES-256-GCM）加密落库。
- **中心 ↔ go-rod 无头浏览器**：自媒体发文与 AI 测评都靠 go-rod 驱动 Chromium 在真实网页端操作，出口经代理 IP 池（逐企业可切共享/独享）。
- **节点 ↔ 中心（联邦边界）**：节点不直连 LLM / 媒体供应商，所有需要密钥或底价的动作经 `FedClient` 实时回中心履约；中心地址 `compiledCentralAPI` 编译期固化，代理无法在 config 篡改。

### 1.3 三端（四入口）总览

用户口径上是"三角色"（超管 / 企业 / 代理），代码里再细分出代理域的两个子角色，外加一个无 cookie 的联邦节点入口，共构成 **四个前端/接入入口**。它们各自独立的 cookie、路由前缀与角色门禁，是整套权限模型的骨架：

| 入口 | 前端 SPA | 路由前缀 | Cookie | 允许角色 | 中间件链 | 核心职责 |
| --- | --- | --- | --- | --- | --- | --- |
| **超管** | `admin-web` | `/api/v1/admin` | `geo_admin_token` | `super_admin` | `Auth(super_admin)` | 平台运营：组织全生命周期、供应商/模型池、支付通道、差价分账、节点 license 签发与发布包、平台规则与系统设置、跨租户审核与看板 |
| **企业** | `portal-web` | `/api/v1/portal` | `geo_portal_token` | `org_admin` / `org_user` | `Auth → TenantGate(enterprise)` | 内容生产闭环：文章/批量生成、AI 官网、知识库、关键词矩阵、媒体广场投放、自媒体发文、AI 测评、钱包充值 |
| **代理** | `agent-web` | `/api/v1/agent` | `geo_agent_token` | `agent_admin` / `agent_user` | `Auth → TenantGate(agent) → AgentAudit` | 分销管理：旗下客户全生命周期、加价定价与收益提现、白标品牌/域名、用量与审计、客户审核（投放+自动任务）、新客自费赠送 |
| **节点** | （复用上述 SPA，不挂 `agent-web`） | `/api/v1/node` | 无（用 `X-Node-License` 头） | 由 license 解析归属代理 | `NodeLicense (→ NodeRateLimit)` | 联邦端点：account/计费 consume/退款/媒体 publish/AI complete-stream/充值/数据迁移/模板拉取等 |

几条贯穿三端的设计约束（二开必须理解，否则容易写出越权或漏门禁的代码）：

1. **角色五枚举，tenant_id 分层**。`super_admin`（`tenant_id=0`，平台级，不经 `TenantGate`）、`org_admin`/`org_user`（企业域）、`agent_admin`/`agent_user`（代理域，`org_type=agent` 的租户）。代理在数据模型上就是中心里的一类特殊租户。
2. **授权双层收口**。中间件 `TenantGate` 只校验租户存在/类别匹配/未停用/未过期/未迁出；真正的数据隔离靠 handler 层自觉用 `claims.TenantID`（代理端再叠 `parent_agent_id == cl.TenantID`）做 `WHERE` 收口。**没有全局租户注入中间件**，任何 service 调用忘记传 `TenantID` 即越权。
3. **中心专属能力靠 `if !isNode {}` 做后端 404 硬门禁**，与前端菜单裁剪构成纵深防御；节点上 `/api/v1/agent/*` 由前置中间件直接返 404。
4. **节点联邦零信任**：中心签的 JWT 在节点不被信任，节点用自己的 secret 本地签会话（如代入场景的 `node_impersonate`）；license 库里只存 SHA256，明文仅签发时返回一次。

### 1.4 二开提示 / 扩展点

- **认准入口再加接口**：给 `super_admin` 的端点必须挂 `/admin` 组——误挂到 `portal`/`agent` 组会因 `TenantGate` 见 `TenantID<=0` 直接 403 `no_tenant`。
- **新增中心专属功能**：路由务必包在 `if !isNode {}` 内，并同步 `admin-web` 的 `CENTRAL_ONLY_KEYS` 菜单裁剪；漏一个 `if` 就会让节点超管打 URL 绕过菜单访问中心能力。
- **新增联邦计费动作**：`refType` 必须带 action 形成独立命名空间 `node{licenseID}:{action}`（否则各表自增 id 撞桶导致退款错配），且动作必须进 `isBillableAction` 白名单并配种子价，否则"白送"（参见 MEMORY 计费铁律）。
- **DB 字段变更一律走 golang-migrate 迁移文件**（`go:embed migrations`），不要用 gorm `AutoMigrate` 建表；迁移号必须严格大于现有最高号。
- **三套 cookie 互相独立且强制 `SameSite=Lax`**，绝不可设 `None`；新增前端域请用全新 cookie 名，切忌复用以免跨域 token 互通。
- 准确的文件落点与请求生命周期细节，见后续"启动与安装机制""HTTP 路由与中间件""鉴权与多租户"等章节，本章只建立全局心智模型，具体行为以代码为准。

---

## 2. 技术栈与第三方依赖

本章面向首次接触本项目的二开团队，系统梳理 GEO 系统的语言、运行时、关键第三方库及其在代码中的落点。所有版本号、库名均以 `server/go.mod` 与各前端 `package.json` 的实际声明为准；凡资料未直接体现的细节，文中均明确标注"需以代码为准"。

### 2.1 总体技术选型一览

| 层 | 选型 | 说明 |
|---|---|---|
| 后端语言 | Go `1.25.0` | `server/go.mod` 声明 `go 1.25.0`；二开宿主机的 Go 工具链版本必须 ≥ 此值 |
| 后端 Web 框架 | gin-gonic/gin | HTTP 路由 + 中间件 |
| ORM / 数据库 | gorm + MySQL driver | 业务表读写；连接强制 `Local` 时区 |
| 数据库迁移 | golang-migrate | SQL 迁移文件 `go:embed` 进二进制 |
| 缓存 / 队列 | go-redis (v8) | Redis List 做生成任务队列 |
| 向量库 | chromem-go | 本地文件持久化，按租户隔离 collection |
| 内置嵌入模型 | fastembed-go + onnxruntime_go | CGO，BAAI/bge-small-zh-v1.5（384 维） |
| 浏览器自动化 | go-rod/rod | 自媒体发布 + AI 测评截图 |
| 前端框架 | Vue 3 + TypeScript | 三套独立 SPA |
| 前端 UI 库 | Ant Design Vue 4 | 配 UnoCSS 原子化样式 |
| 前端构建 | Vite 5 | 单 bundle 打包，产物经 `go:embed` 进二进制 |

整个系统最终编译为**单个 Go 二进制**：三套前端 SPA 的 `dist` 与 SQL 迁移文件都通过 `//go:embed` 内嵌，无需独立部署 Nginx 静态站或前后端分离运维。这是理解依赖关系的前提。

### 2.2 后端核心依赖（server/go.mod）

下表为 `server/go.mod` 的直接依赖（`require` 第一块），均为生产路径上的关键库：

| 模块 | 版本 | 用途 / 代码落点 |
|---|---|---|
| `github.com/gin-gonic/gin` | `v1.10.0` | Web 框架；HTTP handler 装配 |
| `gorm.io/gorm` | `v1.31.1` | ORM 核心 |
| `gorm.io/driver/mysql` | `v1.6.0` | MySQL 方言驱动 |
| `github.com/go-sql-driver/mysql` | `v1.8.1` | 底层 MySQL 连接驱动 |
| `github.com/golang-migrate/migrate/v4` | `v4.19.1` | 迁移引擎，`infra/db/migrate.go` |
| `github.com/go-redis/redis/v8` | `v8.11.5` | Redis 客户端，`infra/redis`、`infra/queue` |
| `github.com/golang-jwt/jwt/v5` | `v5.3.1` | JWT 签发/校验，`pkg/jwt/jwt.go` |
| `github.com/go-rod/rod` | `v0.116.2` | 浏览器自动化，`infra/browser` |
| `github.com/philippgille/chromem-go` | `v0.7.0` | 向量库，`infra/vector/store.go` |
| `github.com/anush008/fastembed-go` | `v1.0.0` | 内置 embedding（CGO） |
| `github.com/yalue/onnxruntime_go` | `v1.7.0` | ONNX 推理；embedding + 验证码 OCR |
| `github.com/yuin/goldmark` | `v1.8.2` | Markdown → HTML 渲染 |
| `golang.org/x/net` | `v0.47.0` | `html` 子包做 HTML 解析/注入，`render/inlinestyle` |
| `golang.org/x/crypto` | `v0.45.0` | AES-256-GCM + ACME autocert |
| `golang.org/x/image` | `v0.40.0` | 图像处理（封面/插图相关，需以代码为准） |
| `github.com/robfig/cron/v3` | `v3.0.1` | 定时任务（媒体同步等） |
| `github.com/spf13/cobra` | `v1.8.1` | CLI 框架，`cmd/geoctl` |
| `go.uber.org/zap` | `v1.27.0` | 结构化日志 |
| `gopkg.in/natefinch/lumberjack.v2` | `v2.2.1` | 日志文件滚动 |
| `github.com/gorilla/websocket` | `v1.5.3` | WebSocket（AI 测评 viewer 实时通道，需以代码为准） |
| `gopkg.in/yaml.v3` | `v3.0.1` | 配置文件解析（config.yaml） |

> 说明：`go.mod` 第二个 `require` 块全部是 `// indirect` 间接依赖（如 sonic、validator、ysmood/* 等），由上述直接依赖传递引入，二开时一般无需直接关心。

#### 关键依赖的设计注意点

- **LLM 客户端是自研的，不是第三方 SDK**。`go.mod` 中没有任何 OpenAI/厂商 SDK；`server/internal/infra/llm/openai.go` 是一个 OpenAI 兼容的低层 HTTP 客户端（`ChatCompletion` 同步 + `ChatStream` SSE）。接入新 LLM 供应商只要其暴露 `/v1/chat/completions`（及可选 `/v1/embeddings`）即可，用 `llm.New(baseURL, apiKey, model)` 构造，**无需引入新依赖、无需改 `infra/llm`**。
- **嵌入向量按优先级逐级回落**（见 `internal/domain/embedding/service.go` 头部注释与 `Embed()` 实际逻辑）：① **优先**走租户配置的 apiprovider，即 OpenAI 兼容的 `/v1/embeddings`（`useAPI = perr==nil` 先判）；② API 不可用时（`!useAPI`）才取内置 ONNX backend（fastembed/onnxruntime，CGO，bge-small-zh）；③ 再回落到纯 Go 的 hash-trick 本地实现（`infra/vector/local_embed.go` 的 `LocalEmbed`，零依赖、384 维）；④ 以上都没有则返回 `ErrNoProvider`。注意 **LLM API 在前、内置模型是回落**，二者顺序不要写反。
- **hash-trick 并非默认可用的兜底**。`service.go` 中 `useHash = !useAPI && !useBackend && s.allowLocal`，它**仅在 env `GEO_ALLOW_LOCAL_EMBED=1` 时才启用**，且代码注明其"质量差"。在既没有 API provider、又未开该 env 的情况下会直接返回 `ErrNoProvider`。准确说法是：CGO=0 时，只要配了 OpenAI 兼容 `/v1/embeddings` 的 apiprovider，RAG 仍可运行；而 hash 兜底必须显式开启 `GEO_ALLOW_LOCAL_EMBED=1` 才生效。
- **onnxruntime_go 一库两用**：既驱动内置 embedding，也驱动自媒体发布的验证码 OCR（`go:embed` 内嵌 ddddocr 模型）。
- **markdown 渲染前后端不同库**：后端用 `goldmark`（Go），前端门户用 `marked`（见 2.4）。两者用途不同，不要混淆。

### 2.3 后端依赖的运行时前置条件

部分依赖对运行/构建环境有硬性要求，二开部署前务必确认：

| 依赖 | 运行/构建要求 | 失败表现 |
|---|---|---|
| fastembed-go / onnxruntime_go | 编译须 `CGO_ENABLED=1`，需 C 工具链（原生 gcc 或 zig） | CGO=0 编出 stub，装机最后一步报"未编译进 embedding 后端" |
| go-redis | Redis 建议开启持久化（AOF/RDB） | 队列基于普通 Redis List，无持久化时重启/逐出会丢未消费任务（`redis.CheckPersistence` 仅告警不强制） |
| gorm / mysql driver | DSN 须带 `loc=Local`，`db.Open` 强制 `Local` 时区 | UTC 宿主机会导致 cron 时区漂移 |
| golang-migrate | 迁移号必须严格大于现有最高号 | 撞号会被 `ValidateSourceMigrations` 在打包期 fail-fast |
| golang.org/x/crypto | master_key 须为 64 个十六进制字符（32 字节） | 长度/格式错则 `crypto.New` 直接构造失败 |
| go-rod | 需可用的 chromium（系统自动准备）+ Linux 运行时 `.so` 依赖 | 缺依赖时 `infra/browser/preflight.go` 给出按发行版的安装命令 |

### 2.4 前端技术栈（三套 SPA 同构）

`portal-web`（企业门户）、`agent-web`（代理控制台）、`admin-web`（超管/节点后台）三套 SPA 共享一套技术栈与工程约定，`package.json` 几乎同构：

| 依赖 | 版本（package.json 声明） | 用途 |
|---|---|---|
| `vue` | `^3.4.38` | 框架核心 |
| `vue-router` | `^4.4.3` | 路由（全部同步 import） |
| `pinia` | `^2.2.2` | 状态管理 |
| `ant-design-vue` | `^4.2.3` | UI 组件库 |
| `@ant-design/icons-vue` | `^7.0.1` | 图标 |
| `axios` | `^1.7.2` | HTTP 客户端（`withCredentials` cookie 鉴权） |
| `dayjs` | `^1.11.13` | 日期处理 |
| `unocss` | `^0.62.3` | 原子化 CSS（含 preset-uno / attributify / icons） |
| `vite` | `^5.4.3` | 构建工具 |
| `typescript` | `^5.5.4` | 类型系统 |
| `vue-tsc` | `^2.1.6` | 构建期类型检查（`build` 脚本先跑 `vue-tsc --noEmit`） |

**仅 portal-web 多出的两个依赖**（admin/agent 没有）：

| 依赖 | 版本 | 用途 |
|---|---|---|
| `marked` | `^18.0.4` | 门户侧 Markdown 渲染（如文章/报告预览） |
| `sortablejs`（+ `@types/sortablejs`） | `^1.15.7` | 拖拽排序 |

#### 前端工程约定（影响二开的硬约束）

- **构建脚本**：三套 `build` 均为 `vue-tsc --noEmit && vite build`，即类型检查不通过则构建失败。`dev` 端口分别为 portal 5174 / agent 5175 / admin 5173（需以 `vite.config.ts` 为准）。
- **刻意单 bundle**：路由组件**全部同步 import**，配合 Vite 的 `inlineDynamicImports` 打成单个 `index.js`。原因是 lazy/dynamic import 会拆 hash chunk，升级后旧 `index.html` 引用旧 chunk 导致 404 死循环。二开新增页面时**切勿改用 lazy import**。
- **cookie 鉴权**：axios `withCredentials: true`，无 `Authorization` header、不用 localStorage token，全靠后端按 `/portal`、`/agent`、`/admin` 子路径签发的独立会话 cookie。
- **产物即代码**：前端 `dist` 被 `go:embed` 编进 Go 二进制（见 `server/cmd/geo-server/main.go` 的三条 `//go:embed`）。**改完前端必须重新 `build` 并重新编译 Go 二进制才生效**。

### 2.5 依赖分层与边界

理解依赖的"摆放位置"比记住版本号更重要。后端依赖按职责分三层：

```
internal/
├── infra/        外部 IO 与重型资源（依赖第三方库的集中地）
│   ├── db/       gorm + golang-migrate
│   ├── redis/    go-redis
│   ├── queue/    go-redis List
│   ├── llm/      自研 OpenAI 兼容 HTTP client
│   ├── vector/   chromem-go
│   ├── embedder/ fastembed-go + onnxruntime_go（CGO）
│   ├── browser/  go-rod
│   ├── nginx/    域名对账（无第三方库，调系统 nginx）
│   └── sitetls/  x/crypto/acme/autocert
├── pkg/          零业务依赖的纯工具
│   ├── crypto/   x/crypto（AES-256-GCM）
│   ├── jwt/      golang-jwt
│   ├── logger/   zap + lumberjack
│   └── seqno/    每租户序号（仅依赖 gorm）
└── render/       输出渲染
    ├── site/     html/template（标准库）
    └── inlinestyle/ x/net/html
```

边界铁律：**第三方库的引用尽量收敛在 `infra/` 与 `pkg/`**，`domain/` 业务层只依赖接口，不直接依赖具体第三方实现。例如 `infra/browser/adapter.go` 把 `*Manager` 适配成 `platform.BrowserProvider` 接口（单向 import，无循环依赖），自媒体发布器只面向接口编程。这让"替换/升级某个底层库"的爆炸半径被限制在单个 infra 子包内。

### 2.6 二开提示 / 扩展点

- **升级第三方库**：优先只动 `infra/`、`pkg/` 内的封装层。升级后必须重跑各前端 `build`（含 `vue-tsc` 类型检查）与 Go 编译，并注意 CGO 依赖（fastembed/onnxruntime）的 C 工具链是否就位。
- **接入新 LLM 供应商**：无需加依赖，复用 `infra/llm` 的自研客户端，对方兼容 OpenAI 协议即可。
- **接入新自媒体平台**：新建 `domain/platform/<x>` 包实现 `platform.Publisher` 接口，复用 `browser.NewProvider` 与 `render/inlinestyle`，**零改 `infra/browser`**（参考 `docs/selfmedia-browser-publisher-playbook.md`）。
- **换内置 embedding 模型**：改 `embedder/assets.go` 的 `ModelName` 与 `ModelDim`（必须同步），并触发所有租户向量库重置——chromem collection 维度在首次写入时锁定，维度变了历史 chunk 会报 `ErrDimensionMismatch`。
- **新增加密敏感字段**：用 `crypto.EncryptWithAAD` 配专属 AAD 做域分隔，不要和 `api_key`/`cookies` 共用无 AAD 的 `Encrypt`，以收敛解密 oracle 的爆炸半径。
- **前端新增依赖要慎重**：三套 SPA 强制单 bundle，引入体积大的库会直接抬高 `index.js` 体积（企业内网环境通常可接受，但需评估）。新增依赖记得三套之间按需保持一致（除 portal 专属的 `marked`/`sortablejs` 外）。
- **避免的坑**：① 前端别用 lazy import；② 后端别在 `domain/` 直接 import 第三方库绕过 `infra/` 封装；③ CGO 依赖在 CGO=0 下会静默退化为 stub，部署后才暴露——构建链路务必确认 C 工具链。

---

## 3. 仓库目录结构总览

本章给出 `geo_system` 仓库的真实目录结构，并对每个关键目录补充"职责说明 + 哪类需求改哪里"，帮助首次接触代码的二开团队快速建立"心智地图"。所有路径以仓库根 `geo_system/` 为基准。

### 3.1 顶层布局

仓库根下有 8 个条目，可分为"一个 Go 后端 + 三套前端 SPA + 部署/文档"四类：

| 顶层目录/文件 | 类型 | 职责 | 备注 |
|---|---|---|---|
| `server/` | Go 后端 | 单 binary，内嵌三套 SPA，承载全部业务逻辑 | 绝大多数后端二开都在这里 |
| `admin-web/` | Vue3 SPA | 超管 + 节点(node)后台，27 个 view | 一份代码两种形态(中心/节点) |
| `agent-web/` | Vue3 SPA | 代理控制台，16 个 view | **中心专属**，节点上不挂载 |
| `portal-web/` | Vue3 SPA | 企业客户门户，57 个 view | 终端客户日常使用入口 |
| `deploy/` | 运维资产 | nginx 模板 + 自定义域名 TLS 脚本 | 随发布包分发，作参考 |
| `docs/` | 设计文档 | 既有设计/调研文档(如自媒体发布 playbook) | 接新平台前先读这里 |
| `README.md` | 文档 | 仓库说明 | — |
| `METRIC_MODULE_CHANGES.md` | 文档 | AI 测评模块变更记录 | — |

> 整体架构关键事实：三套前端经 Vite 构建为 `dist/` 后，被 Go 后端用 `//go:embed` 编进**同一个二进制**，运行时由 `server/internal/app/spa.go` 分别挂在 `/admin`、`/portal`、`/agent` 三个前缀下。也就是说，最终交付物是**单一可执行文件**（外加 config 与 storage 目录），没有独立的前端服务器。

### 3.2 `server/` —— Go 后端

后端采用经典的"cmd 入口 + internal 分层"组织。下面是带注释的目录树（在补充资料基础上以实际代码为准修订）：

```
server/
├─ cmd/                            可执行程序入口（每个子目录一个 main）
│  ├─ geo-server/                  ★主二进制：双模式(未装/已装)，//go:embed 三套前端 dist
│  ├─ geoctl/                      运维 CLI（已实现 version / convert-from-node）
│  ├─ shotdbg/ shotprobe/          AI 测评截图调试探针（一次性工具）
│  ├─ verifypub/ minttoken/        发布/令牌诊断工具（★铁律：发布前必删）
│  └─ captcha-probe/               验证码 OCR 调试 PoC（一次性工具）
├─ internal/                       不对外暴露的实现（Go internal 包机制）
│  ├─ app/                         gin 路由总装 + 中间件 + handler
│  ├─ config/                      config.yaml 加载与默认值
│  ├─ domain/                      ★业务领域层（51 个领域包，DDD）
│  │  └─ platform/                 自媒体发布器（9 平台包 + browserkit + captchaocr + registry）
│  ├─ infra/                       外部 IO 与重型资源封装
│  ├─ pkg/                         零业务依赖的纯工具
│  └─ render/                      markdown→HTML 渲染 + 行内样式注入 + 官网 SSR
├─ configs/                        config.example.yaml（配置样例）
├─ release/source/                 发布产物快照（★由 deploy.ps1 重生成，勿手改）
└─ deploy.ps1                      中心发布包构建脚本（Windows PowerShell）
```

#### 3.2.1 `cmd/` —— 程序入口

| 子目录 | 作用 | 二开关注点 |
|---|---|---|
| `geo-server/` | 主二进制入口。三处 `//go:embed admin-web/dist`、`portal-web/dist`、`agent-web/dist` 把前端编入，再调 `app.SetAdminFS/SetPortalFS/SetAgentFS` 注入 | 新增前端 app 要在此加 embed 指令 |
| `geoctl/` | 运维 CLI(cobra)。已落地 `version` 与 `convert-from-node`(节点降级为中心)；`migrate`/`reset-password` 等规划中未实现 | 新增运维子命令在此加 `*.cobra.Command` |
| `shotdbg/`、`shotprobe/` | AI 测评截图的有头调试/独立复现工具 | 调测截图坏因时用 |
| `verifypub/`、`minttoken/`、`captcha-probe/` | 发布核验 / token 铸造 / 验证码 PoC，均为**一次性工具** | **铁律：发布前必删，不进发布包**（`minttoken` 还硬编码 jwt secret） |

> 节点发布包只编译 `./cmd/geo-server` 与 `./cmd/geoctl` 两个目标，天然不含上述一次性工具。

#### 3.2.2 `internal/app/` —— 路由总装与控制器

| 文件/目录 | 作用 |
|---|---|
| `app.go` | 已安装态下全部路由注册与依赖装配（约 2286 行，是后端的"接线总图"） |
| `install_app.go` | 未安装态的安装向导路由 |
| `spa.go` / `embed.go` | SPA 静态资源服务 + 三端 `embed.FS` 的 setter/getter；`isNode=true` 时不挂 `/agent` |
| `handlers/` | 65 个 HTTP handler（薄控制器，只做参数解析与调 service，不写业务逻辑） |
| `middleware/` | 鉴权 / CORS / 日志 / recovery / 代理审计 |
| `errcode/` | 统一错误码（前端 `client.ts` 据此翻译中文 toast） |

**改这里的典型需求**：新增一个后端接口 → 在 `handlers/` 加 handler 函数 → 在 `app.go` 对应路由组注册。业务逻辑**不要写在 handler 里**，handler 只是入参校验 + 调 `domain` 层 service。

#### 3.2.3 `internal/domain/` —— 业务领域层（核心）

这是后端的核心，共 **51 个领域包目录**（其中 `platform/` 内部还嵌套 9 个平台发布器子包）。每个领域包典型结构为 `service.go`(业务编排) + `models.go`(GORM 模型/状态常量) + 若干 `_test.go`。**多租户 scoped(tenantID) 过滤是贯穿铁律**，`tenant_id=0` 表示平台/超管级共享资源。

按业务能力归为八大类，给出每类的代表领域与"改哪里"对照：

| 业务能力 | 代表领域包 | 这类需求改哪里 |
|---|---|---|
| 租户与权限 | `tenant` `user` `auth` `audit` `branding` `customdomain` `announcement` `systemsettings` | 角色/企业/白标/公告/平台配置 |
| 内容生成 | `generation`(核心) `prompt` `aiprompt` `llm` `knowledge` `embedding` `keywordgroup` `keywordtarget` `conversiongoal` `article` `titlebrand` `imagegen`/`imagejob`/`media` `batchtask` `automation`/`automationexec`/`scheduler` | 文章/关键词/知识库/生图/自动任务 |
| AI 测评 | `metric`(单域承载，内含 prober/analyzer/export/ai_dashboard) | 测评提问/评分/报告/看板 |
| 自媒体发布 | `selfmedia`(编排) `platform`(各平台发布器) `platformaccount` `publish` | 浏览器发文/平台账号 |
| 计费支付 | `wallet`(钱包/分) `credit`(算力值) `pricing`(差价分账) `payment`(充值通道) | 余额/算力/分账/支付 |
| 媒体广场 | `meiti`(媒体采购网对接) | 文章投放到付费网络媒体 |
| 站点与域名 | `site` `chat` `lead` `customdomain` `branding` | 企业 AI 官网/客服/留资 |
| 系统运营/部署 | `install` `migration` `convert` `node`(节点联邦) `apiprovider` `wechatmp` | 安装/迁移/节点/provider |

> `platform/` 子目录是自媒体发布器的"插件区"：`baijiahao`、`toutiao`、`zhihu`、`sohu`、`csdn`、`jianshu`、`cnblogs`、`bilibili`、`netease` 九个平台包，加上 `browserkit`(网络图/goldmark 渲染等基建)、`captchaocr`(纯 Go OCR)、`cookieparse.go`、`registry.go`(进程级注册表)、`mock`。**接新平台只新建一个包、init() 调 `Register(code, ctor)` 注册，不碰共享文件**（详见 `docs/selfmedia-browser-publisher-playbook.md`）。

#### 3.2.4 `internal/infra/` —— 基础设施层

封装一切外部 IO 与重型资源，对外只暴露窄接口；统一设计原则是"失败不阻塞 server 启动"（embedder/browser/nginx 都用异步 resolve + 状态机自愈）。

| 子目录 | 封装内容 |
|---|---|
| `db/` | gorm + MySQL；`migrate.go`(golang-migrate)；`embed.go`(`//go:embed migrations` 把 SQL 迁移编入二进制) |
| `redis/` | go-redis 初始化 + 持久化探测 |
| `queue/` | Redis List 队列(LPUSH/BRPOP)，承载文章生成 job |
| `llm/` | OpenAI 兼容的 Chat Completions / embeddings 低层 HTTP 客户端 |
| `browser/` | go-rod 浏览器池（按 proxy 复用进程、按 account 隔离 cookie + 派生反检测指纹、卡死自愈） |
| `vector/` | chromem-go 向量库（按租户隔离 collection `geo_kb_t<tid>`）+ 零依赖 hash-trick 兜底 |
| `embedder/` | 内置 embedding 小模型(BAAI/bge-small-zh，384 维)，含子进程隔离后端 |
| `nginx/` | 客户自有域名 `server_name` 清单对账 + reload；站点配置渲染 |
| `sitetls/` | autocert(Let's Encrypt) 自动证书签发 |
| `storage/` | ★**空目录、无 .go 代码**，仅作运行时数据落盘根(`storage/vectors`、`embed`、`certs`、`chromium`)，不要误以为有抽象包 |

#### 3.2.5 `internal/pkg/` 与 `internal/render/`

`pkg/` 是零业务依赖的纯工具，可被任意层引用：

| 子目录 | 作用 |
|---|---|
| `crypto/` | AES-256-GCM 加解密(master_key 注入)，`EncryptWithAAD` 做域分隔；强随机密码生成 |
| `jwt/` | HS256 JWT 签发/校验，五角色枚举，支持超管代入(impersonation) |
| `logger/` | zap + lumberjack 日志滚动 |
| `seqno/` | 每租户展示序号原子分配(`tenant_seq_counters`) |
| `version/` | 编译期 ldflags 注入版本信息 |
| `contacts/` | 对话入口确定性正则抽取联系方式（注意与 `generation` 的出口剥离方向相反，刻意分包） |

`render/` 是输出渲染层：`site/`(企业 AI 官网 SSR 引擎，`html/template` 拼装) + `inlinestyle/`(给外发文章注入行内样式，在无站点 CSS 的媒体广场/富文本编辑器里仍可读)。

#### 3.2.6 `release/source/`、`configs/`、`deploy.ps1`

- `release/source/` —— **是产物，不是构建源**。它是 `deploy.ps1` 在打包时从活动的 `server/internal|cmd|pkg` 重生成的快照（节点最终 `go build` 的源闭包，带 `vendor`）。改 Go 逻辑只改活动目录，**绝不手动双写这份陈旧快照**。
- `configs/config.example.yaml` —— 配置样例。
- `deploy.ps1` —— 中心发布包构建脚本：build 三端 SPA → `go:embed` → 交叉编译 → 组 tar.gz。改版本号改脚本顶部 `$Version`/`$Tag` 两行。

### 3.3 三套前端 SPA

三者技术栈与目录约定完全一致：Vue 3.4 + Vite 5 + ant-design-vue 4 + Pinia 2 + vue-router 4 + UnoCSS，统一 `src/{api,stores,router,layouts,views,components}` 布局，鉴权全走 cookie(`axios withCredentials`，无 token header / 无 localStorage)。

```
<app>-web/
├─ vite.config.ts                  base=/<app>/、dev proxy /api→8200、单 bundle(关闭 chunk 拆分)
├─ src/
│  ├─ main.ts                      入口 + 全局错误兜底(chunk 失败限流 reload)
│  ├─ api/client.ts                axios 实例 + 响应拦截器(错误码翻译/401 事件)
│  ├─ api/*.ts                     每个业务一个 xxxApi 对象
│  ├─ router/index.ts             ★全部同步 import(防 lazy chunk 升级死循环)
│  ├─ stores/                     Pinia(含 branding 白标 store)
│  ├─ layouts/                    主框架(菜单/顶栏)
│  ├─ views/                      页面
│  ├─ components/                 复用组件
│  └─ config/menu.ts             菜单单一数据源(admin/agent 有；portal 无)
```

| SPA | 受众 | base / dev 端口 | view 数 | 关键差异 |
|---|---|---|---|---|
| `portal-web` | 企业客户 | `/portal/` · 5174 | 57 | 菜单**内联**在 `MainLayout.vue` 的 computed(非 config)；feature-flag 驱动菜单 |
| `agent-web` | 中心代理 | `/agent/` · 5175 | 16 | **中心专属**，节点上不部署；`config/menu.ts` 单一数据源 |
| `admin-web` | 超管 + 节点 | `/admin/` · 5173 | 27 | 一份代码两形态，靠 `isNode` + `CENTRAL_ONLY_KEYS`/`NODE_ONLY_KEYS` 裁剪 |

**改这里的典型需求**：
- portal 新增页面 → 建 `views/XxxView.vue` → `router/index.ts` **同步 import** + 加 children → `api/` 加模块 → 在 `MainLayout.vue` 的 `menuItems` 与 `parentMap` 两处补菜单。
- admin/agent 新增页面 → 同上，但菜单只需改 `config/menu.ts`(key 必须等于路由 name，侧栏/⌘K/面包屑/标题自动派生)。

### 3.4 `deploy/` 与 `docs/`

- `deploy/nginx/` —— 中心版 stock nginx 客户自定义域名站点模板(`geo-nginx-stock.conf` 等)；`deploy/scripts/` —— acme.sh 自动签/续期脚本(`geo-cert-setup.sh`、`geo-cert-cron.sh`)。随中心发布包作参考，不自动应用。节点版的同款逻辑内联在 `server/internal/domain/node/deploy_assets.go`。
- `docs/` —— 既有设计/调研文档，接新自媒体平台前应先读 `selfmedia-browser-publisher-playbook.md`。

### 3.5 二开提示与扩展点

按"想做什么 → 主要落点"给出快速索引（详见各专章），并附该处的关键坑：

| 想做的事 | 主要落点 | 坑/约束 |
|---|---|---|
| 加一个后端接口 | `handlers/` + `app.go` 注册 + 对应 `domain` service | handler 不写业务逻辑；service 必须 scoped(tenantID) |
| 加一张数据表 | `domain/<x>/models.go` + `infra/db/migrations/` 新 SQL | **不用 gorm AutoMigrate**；迁移号必须严格大于现有最高号(先 `ls` 别假设) |
| 加一个可计费动作 | `pricing` 加档位 + `credit`/`wallet` 扣费 | **必须配种子价否则白送**；遵守先投后退/退算力与退钱包互斥等四大不变量 |
| 接一个自媒体平台 | `domain/platform/` 新建包 + `Register()` | 只新建包不碰共享文件；先读 playbook |
| 接一个 AI 测评平台 | `metric/prober/` 加平台规则 | 无需动 `metric/service.go` |
| 接一个支付通道 | `payment` 加 Provider 实现 | 密钥 AES-GCM 加密存库；回调须验签 + 幂等 |
| 加一个前端页面 | 见 §3.3（注意 portal 与 admin/agent 菜单维护方式不同） | **绝不用 lazy/dynamic import** 路由组件 |
| 加节点专属/中心专属逻辑 | 后端配 `isNode` 门禁 + 前端双处(`menu.ts` 标记 + `server.ts` KEYS) | 双处必须一致，否则菜单隐藏但 URL 可直达 |

**三条贯穿全仓库的红线**（详见对应专章）：
1. **多租户隔离**是铁律——所有 service 读写经 `scoped(tenantID)` 过滤，菜单/feature-flag 只是 UX 层，权威门禁必须在后端。
2. **敏感字段(api_key/cookies/支付/公众号密钥)** 统一 AES-256-GCM 加密落库，`master_key` 是唯一钥匙。
3. **`release/source/` 与前端 `dist/` 都是产物**——改 Go 改活动 `server/`，改前端后必须重新 build 并重编二进制；别手动双写产物快照。

> 准确性说明：本章目录树与计数（领域包 51 个、平台发布器 9 个、handler 65 个、portal/agent/admin 视图 57/16/27、`app.go` 约 2286 行）均以当前仓库实际为准；补充资料中"52 个业务域"的口径与实际目录数略有出入，已按代码修订为 51。具体职责细节请以各子系统专章及源码为准。

---

## 4. 后端分层架构与请求生命周期

本章面向第一次接触本项目源码、准备做二次开发的研发团队，自底向上拆解后端的分层结构，然后用一个真实请求（企业在门户发起"文章生成"）把每一层串起来走一遍。读完本章你应当能回答三个问题：一个 HTTP 请求从 TCP 落地到返回 JSON 经过了哪些环节、业务逻辑应该写在哪一层、以及在哪一层做扩展才安全。

### 4.1 分层总览

后端是一个基于 gin 的 **单二进制单体**，编译产物 `geo-server` 同时承担"中心"与"独立部署节点"两种形态（详见第 3 章启动机制）。代码自上而下分为五层，依赖方向**单向向下**——上层持有下层接口/指针，下层绝不反向 import 上层：

```
                      ┌─────────────────────────────────────────────┐
   ① cmd 入口         │  cmd/geo-server/main.go                      │
                      │  config.Load → 双模式分流 → //go:embed 三套SPA │
                      │  isInstalled() ? runFullMode : runInstallMode │
                      └───────────────────────┬─────────────────────┘
                                              │ app.New() 装配
                      ┌───────────────────────▼─────────────────────┐
   ② app 装配+路由    │  internal/app/app.go (~2287 行)              │
                      │  New(): 注入 DB/Redis/cipher/JWT/~60 service  │
                      │  Run(): Recovery→RequestLog→CORS→SiteHost     │
                      │  registerRoutes(): install/public/admin/      │
                      │     portal/agent/node 六组 + isNode 裁剪      │
                      └───────────────────────┬─────────────────────┘
                                              │ 组中间件: Auth→TenantGate→(CertGate)
                      ┌───────────────────────▼─────────────────────┐
   ③ handlers 薄控制器│  internal/app/handlers/*.go (~65 文件)        │
                      │  MustClaims 取租户/用户 → 参数解析 → 调 service │
                      │  → errcode.JSON / gin.H 返回。不写业务逻辑      │
                      └───────────────────────┬─────────────────────┘
                                              │ 调用 domain 接口
                      ┌───────────────────────▼─────────────────────┐
   ④ domain service   │  internal/domain/<bounded-context>/          │
                      │  全部业务规则/事务/计费/多租户隔离/状态机       │
                      │  (article generation / metric / mediasquare …)│
                      └───────────────────────┬─────────────────────┘
                                              │ 经接口调用基础设施
                      ┌───────────────────────▼─────────────────────┐
   ⑤ infra 基础设施   │  internal/infra/{db,redis,llm,browser,…}      │
                      │  GORM / go-redis / LLM 客户端 / go-rod / 向量库 │
                      │  migrate / crypto / jwt signer / queue        │
                      └─────────────────────────────────────────────┘
```

每一层的物理位置与职责：

| 层 | 目录 | 职责 | 关键约束 |
|---|---|---|---|
| ① cmd 入口 | `server/cmd/geo-server/main.go` | 进程启动、双模式判定、SPA embed 注入、self-restart | 不含业务逻辑；只做装配前的分流 |
| ② app 装配 | `server/internal/app/app.go`、`spa.go`、`middleware/`、`errcode/` | DI 装配、全局中间件、路由注册、错误翻译 | 路由按 `isNode` 裁剪；中间件顺序敏感 |
| ③ handlers | `server/internal/app/handlers/` | 薄控制器：解析参数→调 service→序列化 | **禁止写业务逻辑**；租户隔离靠传 `cl.TenantID` |
| ④ domain | `server/internal/domain/<context>/` | 业务规则、事务、计费、状态机、多租户过滤 | 通过接口被 handler 与后台 loop 共同调用 |
| ⑤ infra | `server/internal/infra/{db,redis,llm,browser,…}` | 外部资源访问的薄封装 | 只做 I/O，不含领域规则 |

> 一个反直觉但重要的事实：**没有"全局租户注入中间件"**。`TenantID` 来自 JWT claims（由 `middleware.Auth` 解析后存入 ctx），`TenantGate` 只校验租户有效性/类别、不注入。每个 handler 必须自觉地用 `middleware.MustClaims(c).TenantID` 取出并传给 service——这是多租户隔离的命门，详见 4.5 与本章末尾的"坑"。

### 4.2 app 装配层：依赖注入与启动顺序

`App` 结构体（`app.go`）在 `New()` 里一次性构造约 60 个 domain service，采用**构造函数显式注入**为主、`SetXxx` setter 为辅的方式。setter 的存在是为了打破构造先后顺序的循环依赖，例如：

```go
// 摘自 app.go 装配逻辑(示意):worker 早于 imageJobSvc 构造,故事后回填
a.worker.SetImageJobs(a.imageJobSvc)
// 自媒体发文 service 晚于批量/自动执行 service,故回填
a.batchPublishSvc.SetSelfmedia(a.selfmediaSvc)
// 节点形态额外注入 fed 客户端(向中心履约计费/拉模型)
a.pricingSvc.SetCentral(a.fedClient)
```

`Run()` 随后挂载全局中间件并注册路由，**中间件挂载顺序即执行顺序**（`app.go:845` 起）：

```go
func (a *App) Run() error {
    r := gin.New()
    r.Use(middleware.Recovery(a.log))    // 1. panic 捕获 → zap 记 stack + 500 JSON
    r.Use(middleware.RequestLog(a.log))  // 2. 请求日志(method/path/status/latency,4xx warn/5xx error)
    r.Use(middleware.CORS(a.cfg.CORS))   // 3. CORS(disabled 时全透传)
    a.registerRoutes(r)                  // 内部首个 Use 是 SiteHost(自定义域名 SSR 反查)
    // … mountSPAs(r, isNode) 在 line 2278 …
}
```

`registerRoutes()` 顶部计算一次 `isNode := node.IsNode() || a.cfg.Node.Mode == "node"`，这个布尔贯穿整段路由注册，用于裁剪中心专属能力（见 4.3）。

### 4.3 路由分组、鉴权与中间件叠加

路由按**访问者身份**分 6 大前缀组，每组叠加的中间件不同：

| 组前缀 | 受众 | 组中间件链 | 节点形态 |
|---|---|---|---|
| `/api/v1/install` | 安装向导 | 无（已装态仅留 `/status`） | 同样挂载 |
| `/api/v1/public` | 免登录 | 无（登录/回调/SSR反查/公开看板） | 同样挂载 |
| `/api/v1/admin` | 超管 | `Auth(super_admin)` | 中心专属能力 `if !isNode` 不注册 |
| `/api/v1/portal` | 企业 | `Auth(org_admin/org_user)` + `TenantGate("enterprise")` | 挂载 |
| `/api/v1/agent` | 中心代理 | `Auth(agent_admin/agent_user)` + `TenantGate("agent")` + `AgentAudit` | 节点上**前置匿名 404** |
| `/api/v1/node` | 联邦节点 | `NodeLicense`（`X-Node-License` 头）；其下 `aiG` 子组再叠 `NodeRateLimit` | 中心提供，节点调用 |

portal 组的实际定义（`app.go:1533`）：

```go
portalG := r.Group("/api/v1/portal",
    middleware.Auth(middleware.AuthConfig{
        Svc:        a.authSvc,
        CookieName: middleware.CookiePortal,                 // geo_portal_token
        AllowRoles: []jwt.Role{jwt.RoleOrgAdmin, jwt.RoleOrgUser},
    }),
    middleware.TenantGate(a.tenantSvc, "enterprise"),         // status=1 + 未过期 + 类别=enterprise
)
```

几个关键的中间件设计要点：

- **`middleware.Auth`**（`middleware/auth.go`）：`extractToken` 优先读 cookie、再回落 `Authorization: Bearer`；解析 JWT → 黑名单检查（带 200ms ctx 超时）→ 角色白名单校验；通过后把 `*jwt.GeoClaims`（含 `UserID/TenantID/Role/Impersonator`）存进 `ctx["geo_claims"]`，handler 用 `middleware.MustClaims(c)` 取出。**三套 cookie 互相独立**（`geo_admin_token` / `geo_portal_token` / `geo_agent_token`），同一浏览器可同时持多端会话。
- **`TenantGate`**（`middleware/tenant_gate.go`）：分级返回——不存在 401、`org_type` 不符 403(`wrong_tenant_type`)、停用 403(`tenant_suspended`)、已迁移 403(`tenant_migrated`)、过期 403(`tenant_expired`)。
- **细粒度门禁不在组级**：`CertVerifiedGate`（认证企业才能做高风险对外/扣费动作）、`StorefrontGate`（立门面功能开关）是**按单条高风险路由挂载**，不是整组。
- **`SiteHost`**（`middleware/sitehost.go`）：`registerRoutes` 内的首个 `Use`，最外层。当请求 Host 命中某已发布企业官网的 `custom_domain` 时，把 `URL.Path` 改写为 `/s/{slug}` 并用 `engine.HandleContext(c)` **重入路由** + `c.Abort()` 终止原链，实现自定义域名 SSR。`/s/` 前缀必须放行以防 HandleContext 死循环。

**双形态硬门禁（isNode 裁剪）**是后端的纵深防御核心：中心专属能力（代理管理、支付通道、差价分账、发布包签发、媒体供应商凭据、平台规则增删）在节点上**根本不注册路由** → 直接 404，而不是依赖前端隐藏菜单的软失败。即便节点超管手动打 URL 也访问不到。

### 4.4 完整链路：企业发起"文章生成"

下面用 `POST /api/v1/portal/articles/generate`（同步 SSE 流式生成，`article.go:487` 的 `GenerateStream`）走一遍五层，这是最能体现"薄 handler + 厚 domain + infra 旁路"的请求。

```
浏览器(portal-web)
  │  POST /api/v1/portal/articles/generate
  │  Cookie: geo_portal_token=<JWT>   Body: {title, keywords, prompt_template_id, model, use_rag, …}
  ▼
┌─ ② 全局中间件链 (执行顺序 = 挂载顺序) ───────────────────────────┐
│  Recovery     → 包裹后续,panic 不会裸奔                          │
│  RequestLog   → c.Next() 后按 status 记日志                      │
│  CORS         → 同源放行 / OPTIONS 204                           │
│  SiteHost     → Host=平台主域,未命中自定义域名 → 放行不改写        │
└──────────────────────────────┬────────────────────────────────┘
                               ▼
┌─ ② portalG 组中间件 ────────────────────────────────────────────┐
│  Auth        → 读 geo_portal_token → Parse JWT → 黑名单(200ms)   │
│                → 角色∈{org_admin,org_user} → ctx[geo_claims]      │
│  TenantGate  → tenantSvc.Get(TenantID):enterprise + status=1     │
│                + 服务期未过期 (否则 403 tenant_expired)            │
│  (注:文章"生成"不挂 CertVerifiedGate——未认证企业允许生成,        │
│   仅"对外发布/媒体投放"才被 cert 拦截)                            │
└──────────────────────────────┬────────────────────────────────┘
                               ▼
┌─ ③ ArticleHandler.GenerateStream (薄控制器) ───────────────────┐
│  cl := middleware.MustClaims(c)          // 取 TenantID/UserID    │
│  c.ShouldBindJSON(&req)                   // 解析 + 400 兜底       │
│  req.Title 空 → 400 "请先填写或生成标题"   // 后端兜底防 API 绕过  │
│  validateGalleryCategoryNonEmpty(...)     // 配图来源校验         │
│  maxSeg := MaxSegmentsForWordRange(...)   // 按字数预估续写段数    │
│  h.Pricing.CheckCreditEnoughN(...)        // 算力预检,不足→200+code│
│  billRefID := pricing.NewBillRefID()      // 预生成会话级幂等计费id │
│  写 SSE 头 (text/event-stream, X-Accel-Buffering:no) + flush      │
│  ctx,cancel := WithTimeout(req.Context(), GenTimeout(maxSeg,30m)) │
└──────────────────────────────┬────────────────────────────────┘
                               ▼
┌─ ④ domain: generation service (业务规则/计费/状态机) ───────────┐
│  · buildTargetCustomerCtx  取关键词矩阵的「面向客户」语境         │
│  · resolveFocusKeyword     rotate/random 选一个聚焦长尾词         │
│  · 组装 prompt(模板插值 + RAG 检索结果 + 知识库 + 转化目标)       │
│  · 分段续写循环:每段一次可计费 LLM 调用,ref=billRefID+i          │
│  · enforceTitleHeading 正文 H1 向标题字段对齐                     │
│  · saveArticle 落库 + 触发 imageJob 配图 + 幂等扣费              │
└───────────┬───────────────────────────────────┬───────────────┘
            ▼ (经接口)                            ▼ (经接口)
┌─ ⑤ infra ────────────────┐         ┌─ ⑤ infra ──────────────────┐
│ llm  → LLM HTTP 流式调用  │         │ db    → GORM 写 article      │
│ redis→ keepalive/队列     │         │ redis → imageJob 入队        │
│ vector→ RAG 召回          │         │ (node 模式: fed → 中心扣算力)│
└──────────────────────────┘         └─────────────────────────────┘
            │
            ▼ SSE event 增量 token 持续回写浏览器,完成发 done 事件
```

链路里几个值得二开者注意的设计：

1. **handler 真的"薄"**：`GenerateStream` 通篇只做参数解析、4 类前置校验（标题非空、配图来源、算力预检、计费 id 初始化）和 SSE 头处理，所有"怎么写文章"的逻辑都在 `domain/generation`。`metric.go` 的注释把这条规约写死了："不在 handler 写业务逻辑，只做参数解析 + 调 service + 返回 JSON"。
2. **计费幂等先于业务**：`billRefID := pricing.NewBillRefID()` 在写 SSE 头**之前**生成（此时还能返回 JSON 错误），它是跨"中心扣费 / 本地扣费 / 失败退费"三处的稳定幂等键，根治了节点形态下成功后漏扣被白嫖的问题。
3. **同步 SSE vs 异步后台**：同一份请求体（`articleGenReq` 字段集）被 `GenerateStream`（同步流式）和 `GenerateAsync`（`article.go:749`，复用批量队列 `queue.Client` push Redis、立即返回 `batch_task_id`）共用。异步路径由后台 `generation.Worker` 消费——这条路径**不经过任何 HTTP 中间件**，见 4.6。

对照一个**确实挂了 CertVerifiedGate 的高风险请求**——媒体广场投放 `POST /api/v1/portal/media-square/orders`：组中间件 `Auth → TenantGate` 之外，路由级再叠 `middleware.CertVerifiedGate(a.tenantSvc)`，企业 `cert_status != verified` 直接 403(`cert_unverified`)；进入 `mediaSquareSvc.Place` 后内部还有 `certGuard` 兜底（service 层不变量）。这正是"对外发布拦、生成放行"的未认证企业策略在两个不同请求上的体现。

### 4.5 响应与错误码规范

**没有统一成功信封。** 成功响应直接 `c.JSON(200, …)`，结构按接口约定：

| 形态 | 示例 | 用于 |
|---|---|---|
| 裸对象 | `{id, title, status, …}` | 单资源 Get/Create |
| 列表信封 | `{items:[…], total:N}` | 分页列表 |
| 操作确认 | `{ok:true}` | 无返回体的写操作 |
| SSE 事件流 | `event: token\ndata: …` | 流式生成 |

**错误格式统一为 `{error: 中文文案, code?: 稳定机器码}`**，由 `errcode.JSON(c, status, err)`（`errcode/friendly.go`）作为 handler 错误出口，内部 `Translate` 把 MySQL 原始错误翻译成友好中文 + 稳定 code：

| 场景 | HTTP 状态 | code 示例 |
|---|---|---|
| 字段过长 | 400 | （1406 翻译）字段超长提示 |
| 唯一冲突 | 400/409 | （1062）已存在 |
| 未登录/token 失效 | 401 | — |
| 角色/租户门禁 | 403 | `cert_unverified` / `storefront_not_enabled` / `tenant_expired` / `wrong_tenant_type` / `tenant_suspended` / `tenant_migrated` |
| 参数错误 | 400 | — |
| 限流 | 429 | — |
| 算力不足 | 200(+code) | `insufficient_credits` |
| panic | 500 | （Recovery 兜底） |

> 注意算力不足返回的是 **200 + code**（`article.go:560`），不是 4xx——便于前端不当成错误而是引导购买。前端 `client.ts` 按 `code` 命中 `FRIENDLY_BY_CODE` 文案表、再回落 `error` 字段。门禁类中间件用 `AbortWithStatusJSON` 直接带 code 返回。

### 4.6 旁路：后台 loop 不经中间件

`Run()` 里 `Start()` 了一批后台 goroutine：`generation.Worker`（消费 Redis 队列）、批量发布对账 loop、自媒体发文对账 loop、媒体广场对账 loop、`scheduler`（自动任务 + `RegisterCron` 夜间媒体同步/充值 sweep）、`metricScheduler`、`nginxReconciler`。

这些**不经过 HTTP 中间件**，因此 `Auth`/`TenantGate`/`CertVerifiedGate` 对它们无效。系统的应对是把认证/功能守卫**下沉到 service 层**作为不变量双保险：`siteSvc.SetCertGuard` / `mediaSquareSvc.SetCertGuard` 让"未认证企业不得对外发布"无论从 HTTP 还是从后台 loop 进入都被拦住。

> 二开命门：**任何新增的"对外/扣费"旁路调用点（后台 loop、cron、节点 fed），都必须确认 service 层有守卫**，不能假设"反正请求都过了中间件"。

### 4.7 二开提示与扩展点

| 你要做的事 | 正确做法 | 坑 |
|---|---|---|
| 加一个 portal 接口 | 在 `app.go` 的 portalG 块复用/实例化 handler，`portalG.METHOD(path, handler)`；handler 里 `MustClaims` 取 `TenantID` 隔离 | 忘了按 `TenantID` 过滤即越权；path id 必须 `parsePositiveID` 防 0/-1 |
| 加 domain service | `App` struct 加字段 → `New()` 按依赖顺序构造 → 被早构造组件依赖则加 `SetXxx` setter | setter 漏调 → 运行时 nil panic |
| 加中心专属功能 | 路由注册包在 `if !isNode {}`（后端硬门禁），同步 admin-web 的 `CENTRAL_ONLY_KEYS` 菜单 | 漏一个 `if` → 节点超管打 URL 绕过菜单访问中心能力 |
| 加节点专属功能 | 包在 `if isNode {}` 或 `if a.fedClient != nil {}` | — |
| 加错误码 | `errcode/friendly.go` 的 `Translate` 加分支返回 `(code, 中文msg)`，前端 `client.ts` 的 `FRIENDLY_BY_CODE` 同步 | 只加后端、前端不识别 → 露原始 error |
| 加中间件 | 写进 `middleware` 包，挂到对应组的 `r.Group(prefix, mw...)`；依赖 claims 的必须排在 `Auth` 之后 | 顺序错（如把 CertGate 放 Auth 前）→ 取不到 claims |
| 加高风险对外/扣费动作 | 路由级挂 `middleware.CertVerifiedGate(a.tenantSvc)`，并在 service 层加 certGuard | 只挂中间件不挂 service 守卫 → 后台 loop 旁路漏防 |
| 加自媒体发布平台 | 在 `selfmedia` 平台包新建 publisher 子包并 `init()` 注册，**无需改 `app.go`**（空导入触发注册） | 见 MEMORY 的 selfmedia-browser-publisher-playbook |

需要重点警惕的几个工程坑：

- **租户隔离零兜底**：没有全局租户注入中间件，service 调用忘传 `cl.TenantID` 即跨租户越权。新接口务必沿用 `ListOpts{TenantID: cl.TenantID}` 这类显式传参约定。
- **响应结构不统一**：成功体在裸对象 / `{items,total}` / `{ok:true}` 之间不一致，新接口请沿用就近约定，别再发明第四种。
- **cookie 必须 `SameSite=Lax`**：三套 cookie 都设 HttpOnly + Lax，绝不可设 `None`（会破坏节点更新等破坏性写的 CSRF 防护）。
- **限流/CORS/NodeRateLimit 在 Redis 或配置故障时 fail-open 放行**：它们是降级友好的，不能作为安全唯一防线。
- **巨型 handler 文件**：`node.go`(83KB)、`agent.go`(51KB)、`metric.go`(47KB) 等，改动时用 Grep 定位具体方法，**勿整文件 Read**。
- **`release/source` 是产物快照而非构建源**：改 Go 代码不要手动双写 `source/`，由 deploy 重生成（见第 3 章与 MEMORY 的 release-source 笔记）。

---

验证完毕：磁盘上 `server/internal/domain/` 实有 51 个子域目录（与摘要逐一对齐，"52" 为摘要笔误）。下面按实际目录撰写。

## 5. 领域模块全景（Domain Catalog）

`server/internal/domain` 是后端的业务核心层，采用 DDD 风格分包：每个子目录即一个领域包，典型结构为 `service.go`（业务编排）+ `models.go`（GORM 模型与状态常量）+ 若干 `_test.go`，HTTP `handler` 层只负责参数解析并转调 `service`，不写业务逻辑。本章把目录下**全部 51 个子域**（经 `ls server/internal/domain/*/` 核实，摘要中"52"为笔误，以代码为准）归为八大业务能力，作为二开者的总索引。

贯穿全层的三条铁律请先记住，后续各域不再重复：

| 铁律 | 说明 |
|---|---|
| 多租户 scoped | 几乎所有 service 读写都经 `scoped(tenantID)` 强制过滤；`tenant_id=0` 表示平台/超管级共享资源，不可与业务租户混用；`knowledge` 等域对 `tenant_id<=0` 直接拒绝 |
| 敏感字段加密 | `api_key` / `cookies` / 支付密钥 / 公众号密钥统一 AES-256-GCM 经 `master_key` 加密落库 |
| 中心权威 | 白标 SaaS 三域（平台超管 / 中心代理 / 企业客户）+ 独立部署节点（node）；资金与 AI/媒体能力以中心为唯一权威，节点经联邦回中心履约（密钥不下发） |

### 5.1 租户与权限（8 个域）

身份、组织、白标与平台级配置，是所有其它域的承载底座。

| 域名 | 职责 | 主文件路径 |
|---|---|---|
| `tenant` | 企业/组织管理（`org_type` enterprise/agent，`tenant_id=0` 平台级）：建/暂停/删企业、服务期限 | `server/internal/domain/tenant/service.go` |
| `user` | 用户与五角色（super_admin/org_admin/org_user/agent_admin/agent_user）；Create 收口 role↔org_type 一致性，bcrypt cost=12 | `server/internal/domain/user/service.go` |
| `auth` | 登录鉴权（admin/portal 双入口，JWT 经 HttpOnly Cookie，登出走 Redis 黑名单），区分五角色入口 | `server/internal/domain/auth/service.go` |
| `audit` | 代理操作审计日志，由 agentG 审计中间件对成功写请求自动落库；代理看本代理、超管看全部 | `server/internal/domain/audit/service.go` |
| `branding` | 代理白标（二级域名/自有域名/主题色/logo），唯一键冲突翻译为友好报错，依赖 `customdomain` | `server/internal/domain/branding/service.go` |
| `customdomain` | 自有域名 TLS（证书签发状态推导/provision/setup），以本机证书目录落盘文件为单一事实来源 | `server/internal/domain/customdomain/customdomain.go` |
| `announcement` | 公告系统：超管/代理按受众（直属客户/中心代理/节点代理）+页面发布，客户端按频率弹窗+公告中心 | `server/internal/domain/announcement/service.go` |
| `systemsettings` | 平台级 KV 配置中心（超管 UI 调参 5s 内生效，进程内 5s TTL 缓存+写时主动失效） | `server/internal/domain/systemsettings/service.go` |

### 5.2 内容生成（19 个域）

从关键词到成稿再到配图的完整内容流水线，是系统体量最大的能力簇。

| 域名 | 职责 | 主文件路径 |
|---|---|---|
| `generation` | 文章生成 pipeline（取模板→RAG 检索→拼 messages→LLM 流式→入库），含 worker 批量、长文分段续写、联系方式过滤 | `server/internal/domain/generation/service.go` |
| `prompt` | 提示词模板（`tenant_id=0` 系统级 / >0 私有，`is_system` 不可删），按 `code` 稳定引用 | `server/internal/domain/prompt/service.go` |
| `aiprompt` | 集中拼装"企业上下文"（名称/行业/联系方式/知识库片段），供关键词/转化目标/模板/生图/配图 5 个 AI 入口共用，保证 prompt 口径一致 | `server/internal/domain/aiprompt/context.go` |
| `llm` | 业务层 LLM 服务，从 `apiprovider` 选 driver，封装 SSE 心跳/超时（单流≤240s，心跳 15s） | `server/internal/domain/llm/service.go` |
| `knowledge` | 企业知识库（切片→batch embedding→chromem 向量按租户隔离），强制 `tenant_id` 过滤，含检索/重排 | `server/internal/domain/knowledge/service.go` |
| `knowledgecategory` | 企业自定义知识库分类（与 image/article category 对齐，默认桶0+软删归零） | `server/internal/domain/knowledgecategory/service.go` |
| `embedding` | 业务层 embedding 服务，按优先级选后端（provider→内置 ONNX→hash trick），batch 压调用+LRU 缓存 | `server/internal/domain/embedding/service.go` |
| `keywordgroup` | 关键词矩阵（core/industry/region/prefix/suffix 5 维笛卡尔展开）+AI 拓词/机械组合 | `server/internal/domain/keywordgroup/service.go` |
| `keywordtarget` | 关键词覆盖目标（主词/副词，每词 target_count/published_count，发布时 IncrPublished 累计） | `server/internal/domain/keywordtarget/service.go` |
| `conversiongoal` | 企业转化目标 CRUD（每企业≤10条）+AI 生成，作为文章生成 prompt 的 CTA 锚点 | `server/internal/domain/conversiongoal/service.go` |
| `article` | 文章 CRUD 与状态机（approved→published），企业自管免提审，多租户 scoped 过滤 | `server/internal/domain/article/service.go` |
| `articlecategory` | 企业自定义文章分类（每企业自维护、同租户 name 唯一、软删时引用文章 `category_id` 置0） | `server/internal/domain/articlecategory/service.go` |
| `titlebrand` | 自动任务单篇标题处理（时间标签+二次优化+可选品牌词），LLM 失败降级回落，品牌名全程变量化 | `server/internal/domain/titlebrand/titlebrand.go` |
| `imagegen` | 文生图业务封装（对接多米 duomiapi 异步生图），从 `apiprovider` 选 kind=image，轮询+重试 | `server/internal/domain/imagegen/service.go` |
| `imagejob` | 生图任务编排+后台 worker（Submit 立即落库后台 goroutine 跑），状态 pending→running→succeeded/failed，RestartZombies 兜底 | `server/internal/domain/imagejob/service.go` |
| `imagecategory` | 企业自定义图库分类（与 articlecategory 对齐，`category_id=0` 默认虚拟桶不可删） | `server/internal/domain/imagecategory/service.go` |
| `media` | 企业图库（仅图片，本地上传/外链/AI 生成入库），表名沿用 `media_items`，按 tenant/yyyymm 存盘 | `server/internal/domain/media/service.go` |
| `articlecover` | 文章封面图处理工具（compress 压缩 + localize 本地化反解图片引用），无 service | `server/internal/domain/articlecover/compress.go` |
| `batchtask` | 批量文章生成任务状态机（pending→running→done/failed），kind 区分批量与单篇后台生成 | `server/internal/domain/batchtask/service.go` |

> 自动化调度三件套 `automation` / `automationexec` / `scheduler` 因与"系统运营"高度耦合，归入 5.8 节统一说明。

### 5.3 AI 测评（1 个域）

| 域名 | 职责 | 主文件路径 |
|---|---|---|
| `metric` | AI 测评域：跨豆包/DeepSeek 等平台提问→截图+抓答复→多维评分报告。单域内含 service/scheduler/analyzer/aggregator/prober（各平台规则）/export（PDF）/ai_dashboard（数据看板）。依赖 `proxy` 做租户级共享 IP、`platformaccount` 存登录态 | `server/internal/domain/metric/service.go` |

### 5.4 自媒体发布（4 个域）

go-rod 驱动的浏览器发文体系（体系 B），企业自助登录后发布到自家账号。

| 域名 | 职责 | 主文件路径 |
|---|---|---|
| `selfmedia` | 自媒体浏览器发文编排（企业交互式登录各平台→选文章发布到自家账号，免审留记录），调度+发布前平台规则校验 | `server/internal/domain/selfmedia/service.go` |
| `platform` | 自媒体平台适配器：各平台 Publisher 子包（baijiahao/toutiao/zhihu/sohu/csdn/jianshu/cnblogs/bilibili/netease）+ registry 进程级注册表 + browserkit/captchaocr/cookieparse 基建 | `server/internal/domain/platform/registry.go` |
| `platformaccount` | 企业多平台发布账号（cookies AES-GCM 加密存库），按租户 scoped 隔离，含健康检查 | `server/internal/domain/platformaccount/service.go` |
| `publish` | `publish_records` 表的纯数据模型与状态/审核常量（旧浏览器自动发文体系 A 已下线），被 meiti/selfmedia 复用 | `server/internal/domain/publish/service.go` |

### 5.5 计费支付（4 个域）

资金链：充值→`wallet`→买 `credit`→生成/发文扣费，加价部分经 `pricing` 分账入代理 wallet。

| 域名 | 职责 | 主文件路径 |
|---|---|---|
| `wallet` | 余额钱包域（每租户一条余额分+只增流水），用途=购买算力值/媒体广场扣费，乐观锁版本号 | `server/internal/domain/wallet/service.go` |
| `credit` | 算力值域（每租户一条余量+只增流水），用余额按全局固定兑换率购买；对用户只呈现算力值，不暴露 token | `server/internal/domain/credit/service.go` |
| `pricing` | 差价计费+三方分账（算力值按层级 / 媒体广场按底价阶梯加价；成本→平台、加价→超管/代理收益） | `server/internal/domain/pricing/service.go` |
| `payment` | 支付域（超管配收款通道+充值订单+各通道 Provider 微信/支付宝/银联/易支付），回调验签幂等入账到 wallet | `server/internal/domain/payment/service.go` |

### 5.6 媒体广场（1 个域）

| 域名 | 职责 | 主文件路径 |
|---|---|---|
| `meiti` | 媒体广场（媒体采购网）对接：创建投放挂 pending→超管审核→发稿到上游/退款/状态同步/回调，含计费分账。是文章对外发布到付费网络媒体的通道 | `server/internal/domain/meiti/service.go` |

### 5.7 站点与域名（3 个域）

对外官网与获客闭环（域名 TLS 在 5.1，转化目标在 5.2，此处不重复）。

| 域名 | 职责 | 主文件路径 |
|---|---|---|
| `site` | 站点聚合根 CRUD（Site/Theme/Page/Collection/PublishLog），含 SEO schema.org JSON-LD 生成，按租户/site 隔离 | `server/internal/domain/site/service.go` |
| `chat` | 站点 AI 客服（配置/会话/消息），RAG 只检索 `site_public` 知识，可自动识别留资 | `server/internal/domain/chat/service.go` |
| `lead` | 留资记录（来源 form/chat/api，记录 UTM/Referer/IP/UA，状态 new→contacted→closed/invalid） | `server/internal/domain/lead/service.go` |

### 5.8 系统运营与部署（11 个域）

安装、自动调度、节点联邦、外部 provider 与渠道集成。

| 域名 | 职责 | 主文件路径 |
|---|---|---|
| `install` | 安装向导后端（测 DB/Redis→迁移→写 config→建超管→写 install.lock），含 node→中心 convert 入口 | `server/internal/domain/install/service.go` |
| `convert` | 把已部署节点（代理端）就地升级为独立中心的探测与数据订正核心，命门=沿用原 `master_key` 并硬校验 | `server/internal/domain/convert/convert.go` |
| `migration` | 企业数据迁移到节点（中心侧导出/越权校验/标记迁出），只允许迁本代理名下企业租户表 | `server/internal/domain/migration/service.go` |
| `node` | 独立部署节点联邦的中心侧能力（license 签发鉴权/发布包打包下发/联邦计量分账），资金能力以中心为权威 | `server/internal/domain/node/service.go` |
| `apiprovider` | 管理 LLM/图片 provider 池，按(tenant,kind,enabled,priority)选最优，api_key 加密存储；`tenant_id=0` 平台默认池 | `server/internal/domain/apiprovider/service.go` |
| `proxy` | 出站代理池+平台账号→代理 IP 分配（同平台不复用同 IP 防风控、尽量沿用旧 IP，含共享/独享/租户级共享） | `server/internal/domain/proxy/service.go` |
| `wechatmp` | 微信公众号域（密钥经 master_key 加密落库，access_token 进程内按 appid 缓存+单飞刷新），含回调 | `server/internal/domain/wechatmp/service.go` |
| `automation` | 文章生成+发布的自动任务模板（创建→超管审核→enable 后被调度），校验 cron 表达式 | `server/internal/domain/automation/service.go` |
| `automationexec` | 把一条审核通过的模板翻译成一次完整运行（展开关键词→生成文章→标 approved→建媒体广场投放+生图） | `server/internal/domain/automationexec/service.go` |
| `scheduler` | 自动任务调度器（robfig/cron 注册 enabled+approved 模板→触发 automationexec.Run，热加载 Reload+60s 兜底 sync） | `server/internal/domain/scheduler/service.go` |
| `batchpublish` | 批量生成的"自动发布"出箱+对账（文章与配图都齐后自动投媒体广场/自媒体，(batch_task_id,article_id) 幂等） | `server/internal/domain/batchpublish/service.go` |

### 5.9 关键跨域数据流

几条主链路串起上述领域，二开时按此定位调用点：

| 流程 | 调用链 |
|---|---|
| 文章生成 | handler → `generation.Stream`（`prompt.Get` → `knowledge.Search` RAG → `aiprompt.LoadOrgContext` 拼 messages → `llm.Stream` → 入 `article` 表 approved）→ `pricing` 按段扣 `credit` |
| 批量自动发布 | `batchtask` 入队 → `generation` worker 逐篇产文章+提交 `imagejob` 配图 → `batchpublish.CreateIntent` 写出箱 → 对账 loop 待文章+全部配图齐 → `meiti.Place` / `selfmedia` 投放 |
| 自动任务 | `scheduler`(robfig/cron) 到点 → `automationexec.Run`（`keywordgroup` 展开→`generation` 生成→`article` approved→`meiti` 建投放 pending+`imagejob` 生图） |
| 充值计费 | `payment` 发起充值→Provider 收银台→第三方回调验签→幂等入 `wallet.Deposit`→`credit.BuyCredits` 按兑换率买算力→生成/发文扣 credit/wallet，`pricing` 逐级分账入代理 wallet |
| AI 测评 | `metric.StartTask` → scheduler.executeTask（并发+防封节流）→ prober 各平台提问+截图+抓答复 → analyzer LLM 多维评分 → export 出 PDF |
| 自媒体发文 | `selfmedia.CreateLoginSession`（viewer 交互式登录写回 `platformaccount` 加密 cookies）→ 选文章 → `platform.Registry` 取 Publisher → go-rod 经 `proxy` 发布 → 写 `publish_records` |
| 节点联邦 | `node` 签发 license → 节点鉴权后 AI/媒体/计费经中心 fed 接口履约（密钥不下发）→ 中心按 `NodeAgentTenantID` 隔离计量分账，节点本地只做白标前台+加价 |

### 5.10 二开提示 / 扩展点

- **接新自媒体平台**：在 `platform/` 下新建包（仿 `baijiahao` 样板），`init()` 调 `Register(code, ctor)` 注册 Publisher，`selfmedia` 加 Spec 规则；只新建包不碰共享文件（详见 `docs/selfmedia-browser-publisher-playbook.md`）。
- **接新 AI 测评平台**：在 `metric/prober/` 下加平台规则（DoneDetection/抽取/截图），无需改动 `service`。
- **新增可计费动作**：必须配种子价（否则白送），`pricing` 加 action 档位 + `credit`/`wallet` 扣费；遵守四大计费不变量——先投后退、回执翻转不补扣、dispatch-charge 解耦、退款时退算力与退钱包互斥。
- **新增业务表**：若需每租户展示序号必加 GORM `BeforeCreate` seqno 钩子（`tenant_seq_counters`）；加字段必配 golang-migrate 迁移文件（迁移号严格大于现有最高号），**不要用 gorm AutoMigrate**。
- **新增 LLM/图片 provider 协议**：`apiprovider` 加 Driver 枚举 + `infra/llm` 适配器。
- **接新支付通道**：`payment` 加 Provider 实现（签名/回调验签），整段 config 经 AES-GCM 加密存 `payment_channels`。
- **新增公开发布通道**：复用 `publish.Record` 数据模型+常量；发布成功收敛点必须翻 `article.status`（MarkPublished 不变量）。

避坑要点：

- `category` 三件套（`articlecategory`/`imagecategory`/`knowledgecategory`）的 `(tenant_id,name,deleted_at)` 唯一索引对活跃行（NULL）在 MySQL **不生效**，并发可落重名，靠 Create count 预检兜底；`category_id=0` 是默认虚拟桶，不建行也不可删。
- `release/source` 是**产物非构建源**（deploy 时从活动 server 重生成），别手动双写 Go 改动。
- node 节点与中心**同源同迁移同表**，差异只在二进制形态+config+经中心履约链路；node 模式下中心专属逻辑为死代码，反之亦然。
- 自媒体共享代理=**平台级**，测评共享代理=**租户级**（一企业跨所有 LLM 平台同一 IP），挑代理须排除独享 IP 防"蹭"。
- `convert`（节点→中心升级）的命门是**必须沿用原 `master_key`**，否则既有密文全部解不开。

---

## 6. 基础设施层与公共包

本章讲解 GEO 系统三类"叶子层"代码：`server/internal/infra/`（一切外部 IO 与重型资源的封装）、`server/internal/pkg/`（零业务依赖的纯工具）、`server/internal/render/`（输出渲染）。它们处于依赖图最底层，被 `domain` 层（generation/metric/embedding/knowledge/customdomain/site/platform 等）与 `app` 装配层广泛消费，本身**绝不反向依赖业务逻辑**。

### 6.1 设计总纲：四条贯穿全层的原则

这三个目录下的所有组件遵循同一套约定。理解这四条原则，比逐个记 API 更重要。

| 原则 | 含义 | 体现 |
|---|---|---|
| 构造函数注入 config | 不读全局变量、不自己加载配置，所有依赖经 `New(...)`/`Open(...)` 显式传入 | `llm.New(baseURL,apiKey,model)`、`crypto.New(hexKey)`、`vector.Open(dir,compress,factory)` |
| 对外只暴露窄接口 | 每个包只导出少量出口函数，内部实现可随意重构 | `db` 仅 `Open`+`Close`；`crypto` 仅 5 个方法 |
| 失败不阻塞 server 启动 | 重型基建（embedder/browser/nginx）用"异步 resolve + 状态机/重试自愈"，不可用时降级而非崩溃 | `NewApp` 用 `go Resolve()` 异步预热；embedding 回退 LLM provider |
| 依赖方向单向 + 接口解耦 | `infra` 可单向 import `domain` 做适配，`domain` 反向只依赖接口避免环 | `browser/adapter.go` 实现 `platform.BrowserProvider`，platform 不反向 import infra |

> 二开总提示：往这三个目录加代码时，先问自己"它有业务知识吗"。如果有（比如知道某张业务表、某个计费规则），它就**不属于这一层**，应放进 `domain`。叶子层只该懂"怎么和 MySQL/Redis/浏览器/LLM 打交道"，不该懂"为什么打交道"。

> 重要坑：`server/internal/infra/storage/` 是**空目录，无任何 `.go` 文件**（已核实）。它只是运行时数据落盘根目录（`storage/vectors`、`storage/embed`、`storage/certs`、`storage/chromium`），不要误以为存在一个 `storage` 抽象包去 import 它。

---

### 6.2 infra/db — MySQL 与数据库迁移

| 文件 | 职责 |
|---|---|
| `infra/db/db.go` | gorm 打开 MySQL：连接池、ping 验证、强制 `Local` 时区、`PrepareStmt`、迁移时禁外键约束。对外仅 `Open`+`Close` |
| `infra/db/migrate.go` | golang-migrate 包装：`AutoMigrate`（启动跑 pending）、`RunMigrationsRaw`（安装向导）、`Status`/`Down`/`Force`（geoctl 用）、`ValidateSourceMigrations`（打包前 fail-fast 撞号校验） |
| `infra/db/embed.go` | `//go:embed migrations` 把 SQL 迁移内嵌进二进制，`MigrationsFS()` 暴露给 geoctl 复用同一份 |

要点：

- **时区**：`db.Open` 强制 `Local` 时区，DSN 须带 `loc=Local`。若部署在 UTC 宿主机且 cron 未显式锁时区，会产生时区漂移（参见 media-sync 时区命门），这是历史踩过的坑。
- **迁移源即产物**：迁移 SQL 经 `go:embed` 编进二进制，因此**改服务器上的迁移文件不生效，必须重新打包**。`release/source` 是构建产物而非构建源，不要手动双写。
- **撞号校验**：`ValidateSourceMigrations` 用 iofs 解析器预演整套迁移，在打包期就对撞号 fail-fast。典型撞号场景是 tar 解压新包时覆盖不删，旧 `source/` 里残留孤儿迁移。迁移号必须严格大于现有最高号（golang-migrate 会跳过比当前 version 低的号）。

```go
// 启动主链路（cmd/geo-server/main.go 中调用）
gdb, _ := db.Open(cfg)        // 连接池 + Local 时区
_ = db.AutoMigrate(gdb)       // 跑 go:embed 里所有 pending 迁移
```

> 二开提示：新增字段必须配 golang-migrate 迁移文件（**不要靠 gorm AutoMigrate 自动加列**）；新建迁移先 `ls migrations` 确认真实最高号，再 +1。

---

### 6.3 infra/redis 与 infra/queue — 缓存与任务队列

| 文件 | 职责 |
|---|---|
| `infra/redis/redis.go` | go-redis 初始化 + ping；`CheckPersistence` 探测 AOF/RDB 持久化（探测不可用时宁可不报，避免误告警） |
| `infra/queue/queue.go` | 基于 Redis List 的队列（`LPUSH`/`BRPOP`）；定义 `GenerateJob`（文章批量/单篇生成 payload）；出口 `EnqueueGenerate`/`BlockingPopGenerate`/`Length` |

`GenerateJob` 里有一个关键字段 `BillRefID`——会话级稳定计费 id，保证同一次生成在重试/续写时计费幂等收敛（与分段续写按段计费 `base+i` 配合）。

> 重要坑：queue 是**普通 Redis List**。当 Redis 没开持久化时，重启或内存逐出会丢未消费的 job。`redis.CheckPersistence` **仅告警，不强制**——生产环境务必给 Redis 开 AOF。

文章批量生成的完整数据流：

```
app/handlers/batchtask.go
  → queue.EnqueueGenerate(LPUSH GenerateJob)
    → generation/worker.go: BlockingPopGenerate(BRPOP 阻塞消费)
      → llm.ChatStream 生成
        → saveArticle
```

> 二开提示：要换更可靠的队列（如 Redis Stream 带消费组、或外部 MQ），只需替换 `queue.go` 的三个出口实现，生产者/消费者调用点不动。

---

### 6.4 infra/llm — OpenAI 兼容 LLM 客户端

| 文件 | 职责 |
|---|---|
| `infra/llm/openai.go` | OpenAI 兼容 Chat Completions 低层 HTTP 客户端：`ChatCompletion`（同步）、`ChatStream`（SSE，默认 `include_usage`）；UA 伪装 |
| `infra/llm/embeddings.go` | 同一 Client 的 `/v1/embeddings` 客户端：按 `index` 排序兜底 + count 校验，产物喂 chromem 向量库 |

构造与出口（已核实签名）：

```go
func New(baseURL, apiKey, model string) *Client
func (c *Client) ChatCompletion(ctx context.Context, req ChatRequest) (*ChatResponse, error)
func (c *Client) ChatStream(ctx context.Context, req ChatRequest, onChunk func(StreamChunk)) error
```

> 关键概念：**非流式超时尊重 ctx**。`nonStreamTimeout` 优先采用调用方 `ctx` 的 deadline（批量 worker 5min、metric 长文预算）再加 5s 缓冲，只有无 deadline 才回落 240s。此前曾固定 60s，盖过上层预算，导致几千字长文非流式生成必在 60s 失败、整篇挂掉——这个坑已修复，改这里务必保持"ctx deadline 优先"。

> 二开提示：接入新 LLM 供应商只要它实现 `/v1/chat/completions`（及可选 `/v1/embeddings`），直接 `llm.New(baseURL, apiKey, model)`，**无需改 `infra/llm`**。供应商差异（密钥、模型名、底价）在 domain 层处理。

---

### 6.5 infra/vector 与 infra/embedder — 向量库与内置 embedding

#### infra/vector

| 文件 | 职责 |
|---|---|
| `infra/vector/store.go` | chromem-go 持久化封装，按租户隔离 collection；`AddChunks`/`QueryWithOptions` 接预计算向量；`ErrDimensionMismatch` 维度护栏 |
| `infra/vector/local_embed.go` | 零依赖纯 Go hash-trick（FNV + sign + L2 归一）兜底 embedding，384 维；**仅在显式开启 `GEO_ALLOW_LOCAL_EMBED=1` 时才会被启用**，用于无 provider 又需让 RAG 勉强可跑/测试场景，默认关闭 |

**按租户物理隔离**（已核实）：collection 名按 `geo_kb_t%d`（tenantID）拼接，`collectionName` 对非法 tenantID 报错，`Query` 只在本租户 collection 内搜索——**物理上不可能跨租户检索**。这是多租户数据隔离的硬保证，不是靠 WHERE 过滤。

主要出口：`Open(dataDir, compress, factory)`、`AddChunks`、`Query`/`QueryWithOptions`（topK + metadata where 过滤）、`DeleteByItem`、`DeleteCollection`、`DimByID`。其中 `EmbedFnFactory` 由调用方注入，向量库本身不绑定具体 embedding 实现。

#### infra/embedder

| 文件 | 职责 |
|---|---|
| `embedder/backend.go` + `assets.go` | 内置 embedding 小模型（BAAI/bge-small-zh-v1.5，384 维）；`Backend` 接口抽象推理后端；`ModelName`/`ModelDim` 常量 |
| `embedder/installer.go` | 仿 browser 的状态机（idle/probing/downloading/ready/failed）+ 智能镜像下载 onnxruntime + 模型；失败不阻塞启动，admin 可 `Reinstall` |
| `embedder/backend_subprocess.go` + `worker.go` | 子进程隔离跑 fastembed（`GEO_EMBED_BACKEND=subprocess`）：同 binary `--embed-worker` 模式，stdin/stdout newline-JSON 协议，崩了主进程不挂自动 respawn；cgo build tag |

RAG 检索的 embedding 选择链（优先级回落，已核实 `domain/embedding/service.go` 头注释与 `Embed`）：

```
embedding.Service
  → llm.Embed (/v1/embeddings)       (首选：租户配置的 apiprovider，OpenAI 兼容远程 provider)
  → embedder 内置模型 / 子进程       (次选：本地 ONNX 模型 backend，须 ready)
  → vector/local_embed (hash-trick)  (仅当 GEO_ALLOW_LOCAL_EMBED=1 才退化到此 hash 兜底)
  → ErrNoProvider                    (无远程 provider + 内置 backend 未就绪 + 未开 hash 开关 → 明确报错)
```

> 关键概念（不"保证不空"）：hash 兜底受 env 开关门控——`service.go` 里 `allowLocal` 默认为 `false`，仅当 `GEO_ALLOW_LOCAL_EMBED=1` 时才为 `true`。因此当远程 provider 没配、内置 backend 又未就绪、且该开关未开时，`Embed` 返回 `ErrNoProvider`（**而不是返回空向量、更不是悄悄退化成 hash 向量**），由调用方据此提示用户去配置 provider。只有显式开启 `GEO_ALLOW_LOCAL_EMBED=1`，才会退化到 `local_embed` 的 hash-trick。

> 重要坑（维度锁定）：chromem collection **首次 Add 时锁定向量维度**。一旦切换 embedding provider/model 导致维度变化，而历史 chunk 没重建，`vector.Query` 会返回 `ErrDimensionMismatch`。调用方必须把它识别成结构化的"请重建向量库"提示（用 `vector.IsDimensionMismatch(err)` 判定），而不是抛 5xx。

> 重要坑（cgo）：子进程模式需 `CGO_ENABLED=1` 编译（fastembed 依赖）。节点包若以 `CGO=0` 构建，会报"未编译进 embedding 后端"。`release.go` 须现编现打、带 cgo 工具链（原生 gcc 或跨平台 zig）。

> 二开提示：换内置 embedding 模型须同时改 `embedder/assets.go` 的 `ModelName` 与 `ModelDim`（**两者必须同步**），并触发所有租户向量库重置——否则新旧维度冲突。

---

### 6.6 infra/browser — go-rod 浏览器池（自媒体发文基建）

| 文件 | 职责 |
|---|---|
| `browser/browser.go` | go-rod 浏览器管理器：按 `proxyURL` 复用 chromium 进程、按 `accountID` 用 Incognito 隔离 cookie、按 account 派生稳定指纹（UA/视口/WebGL/Canvas/Audio 噪声等 14 项反检测注入）；`createTabBounded`/`RecreateBrowser` 卡死自愈 |
| `browser/adapter.go` | 把 `*Manager` 适配成 `platform.BrowserProvider`（供自媒体发布器）；建 tab 超时（`ErrBrowserUnresponsive`）即重建浏览器重试一次，解耦无循环依赖 |
| `browser/installer.go` + `preflight.go` | chromium 自动准备（探网选 npmmirror/google 源下载）；Linux 运行依赖 `.so` 检测（`ldd`）+ 按发行版自动 apt/yum 安装或给出精确命令 |

两个核心机制：

**按账号物理隔离 + 稳定指纹**：`Manager` 按 `accountID` 起独立 Incognito 上下文隔离 cookie/storage，并为同一账号派生**恒定**的一组指纹（UA、视口、WebGL、Canvas/Audio 噪声 seed）。同账号永远同一组指纹，跨账号绝不共享，避免平台风控批量识别。

**卡死级联自愈**：`createTabBounded` 用 goroutine 跑 `Page()` + `select` 兜 30s 超时；超时返回 `ErrBrowserUnresponsive`，由 `adapter` 调 `RecreateBrowser` 丢弃被毒化的浏览器、重建并重试一次。`RecreateBrowser` 有去抖防并发互相关掉新浏览器。这避免了"一个卡死浏览器让后续每个发布建 tab 各挂 8min、级联堵死队列"的事故。

> 致命坑（务必牢记）：建 tab **绝对不能**用 browser 级 `Timeout()` + `CancelTimeout()` 去包 `c.browser.Page()`。因为 `Page()` 会在该超时 ctx 下 `initEvents` 建立 page 的事件泵，`CancelTimeout` 会级联取消、连根杀掉这个 page 的事件系统（已复现）。必须用 `createTabBounded` 的 "goroutine + select + 长生 ctx" 方案。

> 坑（指纹版本对齐）：UA 池里的 Chrome 版本号若与真实 chromium 版本不符，版本敏感站（简书、B 站）会判定矛盾而挂。`NewPage` 里的 `alignChromeVersion` 负责对齐真实版本，`buildUAMetadata` 同步伪造 Client Hints（`userAgentData`）。

自媒体发文数据流：

```
platform 发布器
  → Deps.Browser (browser.NewProvider 适配器)
    → IsolatedContextForWithProxy(按账号隔离 + 代理)
      → createTabBounded(建 tab + 注入指纹)
        → 正文经 render/inlinestyle 注入行内样式后灌编辑器
```

> 二开提示：接入新自媒体平台只需新建 `domain/platform/<x>` 包实现 `platform.Publisher`，复用 `browser.NewProvider` 的 `BrowserProvider` 与 `render/inlinestyle`，**零改 `infra/browser`**。完整步骤见 `docs/selfmedia-browser-publisher-playbook.md`。

---

### 6.7 infra/nginx 与 infra/sitetls — 客户自有域名上线

| 文件 | 职责 |
|---|---|
| `nginx/reconciler.go` | 维护客户自有域名 `server_name` 清单文件并 reload nginx：来源由 `DomainSource` 注入，幂等（内容不变跳过），`nginx -t` 失败回滚，启动 + `Kick` + 定时三触发 |
| `nginx/site_template.go` | 统一渲染客户自有域名 HTTPS 站点 nginx 配置（按 SNI 选证书），节点打包期与安装向导期共用，保证三处路径一致 |
| `sitetls/autocert.go` | `golang.org/x/crypto/acme/autocert` 自动签 Let's Encrypt 证书；`HostPolicy` 只放行"已发布且有 ICP 的站点域名"或"代理白标已校验域名"，防滥用 ACME quota |

客户自有域名上线数据流：

```
customdomain 域校验通过
  → nginx.Reconciler.Kick
    → collect 各 DomainSource → render server_name 清单
      → writeFileAtomic → nginx -t(失败回滚) → reload
同时 sitetls.autocert HostPolicy 据 site/Extra 放行该域签证书
```

`sitetls` 通过 `ExtraHostPolicy` 接口接受代理白标域名放行，**不依赖具体域名常量**——这是接口解耦原则的又一处体现。

> 坑：`Reconciler` 的 reload 需要 Go 进程（通常 www 用户）拥有 `sudo NOPASSWD nginx` 权限。否则文件已写、`nginx -t` 已通过，但 reload 失败，只能靠下一轮重试。
> 坑：共享 IP 下，客户域名 server 块**绝不能加 `default_server`**，否则会抢占默认请求。

> 二开提示：`HostPolicy` 是防 ACME quota 滥用的唯一闸门，扩展放行规则时务必保守——任何域名只要进了 HostPolicy 就会触发 Let's Encrypt 签证，被刷会触发速率限制。

---

### 6.8 pkg/crypto — AES-256-GCM 加密与强随机密码

| 文件 | 职责 |
|---|---|
| `pkg/crypto/cipher.go` | AES-256-GCM 加解密（master_key hex 注入）；`EncryptWithAAD`/`DecryptWithAAD` 用 AAD 做域分隔收敛解密 oracle 爆炸半径；`GenerateMasterKey` |
| `pkg/crypto/genpass.go` | `crypto/rand` 拒绝采样生成强随机初始密码，去掉易混淆字符便于人工转述 |

出口（已核实）：

```go
func New(hexKey string) (*Cipher, error)        // hexKey 须 64 hex 字符(32 字节)
func (c *Cipher) Encrypt(plaintext []byte) (string, error)
func (c *Cipher) EncryptWithAAD(plaintext, aad []byte) (string, error)
func (c *Cipher) Decrypt(b64 string) ([]byte, error)
func (c *Cipher) DecryptWithAAD(b64 string, aad []byte) ([]byte, error)
func GenerateMasterKey() (string, error)
```

> 核心概念：**AEAD 域分隔（domain separation）**。`EncryptWithAAD` 把 AAD（如字符串 `prompt-template`）纳入 GCM 认证但**不写进密文**，解密时必须传相同 AAD 才能通过认证。这样即便共用同一个 `master_key`，"只该解模板的解密器"也无法解开用别的 AAD（或无 AAD）加密的 `api_key`/`cookies`——收敛了单点泄露时的解密 oracle 爆炸半径。

> 坑：`crypto.New` 要求 `master_key` 恰为 64 个 hex 字符（32 字节），长度/格式错会直接构造失败。`DecryptWithAAD` 的 AAD 必须与加密时**完全一致**，否则 GCM 认证失败。

> 二开提示：新增加密敏感字段时，配一个**专属 AAD** 做域分隔，不要图省事和 `api_key`/`cookies` 共用无 AAD 的 `Encrypt`。AAD 字符串建议用稳定的业务标识（如 `prompt-template`），一旦上线不可更改否则历史密文全部解不开。

---

### 6.9 pkg/jwt — 鉴权令牌

`pkg/jwt/jwt.go`：HS256 JWT 签发/校验，承载 `GeoClaims`（uid/tid/role/impersonator）。

角色五枚举（已核实），决定前端走哪个 SPA：

| 角色常量 | 值 | 路由 |
|---|---|---|
| `RoleSuperAdmin` | `super_admin` | admin SPA |
| `RoleOrgAdmin` | `org_admin` | portal SPA |
| `RoleOrgUser` | `org_user` | portal SPA |
| `RoleAgentAdmin` | `agent_admin` | agent SPA（org_type=agent 的租户） |
| `RoleAgentUser` | `agent_user` | agent SPA |

出口：`New(secret, issuer)`、`Sign(uid, tid, role, ttl)`、`SignImpersonated(uid, tid, role, impersonatorUID, ttl)`、`Parse(token)`。

**超管代入（impersonation）设计**：`SignImpersonated` 让超管代入企业身份。Claims 里的 `UserID`/`TenantID`/`Role` 反映"被代入的身份"（业务代码沿用同一份逻辑），`impersonator` 字段记录真实操作者。**刻意不引入新角色**，把改动面降到最小。`Parse` 会用 `Role(...).Valid()` 校验 role 合法性。

> 二开提示：新增角色须同时改 `Role` 常量、`Valid()` 的 switch、以及前端路由分发，三处不同步会导致登录后白屏或越权。

---

### 6.10 pkg 其余工具：logger / seqno / version / contacts

| 文件 | 职责 |
|---|---|
| `pkg/logger/logger.go` | zap + lumberjack：控制台始终输出 + 文件滚动（按大小/份数/天数）；`filename` 为空则仅输出 stdout |
| `pkg/seqno/seqno.go` | 每租户展示序号原子分配（`tenant_seq_counters` + `LAST_INSERT_ID` upsert，连接级状态） |
| `pkg/version/version.go` | 编译时 ldflags 注入 `Version`/`BuildTag`/`Commit`/`BuildTime`，`Current()` 返回拷贝防误改 |
| `pkg/contacts/extract.go` | 对话入口确定性正则**抽取**联系方式（手机/座机/400/邮箱/带标签微信 QQ）落客资 |

几个要点：

- **seqno**：每租户独立的展示序号（不是全局自增主键，也不是唯一索引）。分配靠 `tenant_seq_counters` 表配合 `LAST_INSERT_ID` 的 upsert 原子完成。新增带 `seq_no` 的业务表，须在 model 的 `BeforeCreate` 钩子里调 `seqno.Assign`，并把实体常量加进 `seqno.go` 的 `Entity*` 与 `AllEntities`。
- **version**：四个变量靠 `-ldflags` 在编译期注入，`Current()` 返回值拷贝防止运行期被改。节点一键更新的健康检查靠比对 `/api/v1/version` 判断新旧实例。
- **contacts**：注意它是**抽取**方向（从对话提取客户联系方式入库），与 `generation/contacts.go` 的**过滤/剥离**方向（生成文章时删掉联系方式）相反——两者刻意分包，不要混用。

> 二开提示：新增可计费业务表带展示序号时，照 0090 迁移同款给表加 `seq_no` 列并回填，model `BeforeCreate` 调 `seqno.Assign(tx, &seqno, tenantID, entity)`。漏调钩子会导致前端列表序号全是 0。

---

### 6.11 render/site 与 render/inlinestyle — 输出渲染

| 文件 | 职责 |
|---|---|
| `render/site/engine.go` | 企业 AI 官网 SSR 引擎：`html/template` 解析 `page.layout` 成 block 片段拼进 `base.html`，主题 tokens 灌 CSS 变量，未知 block 渲成注释不打挂整页；`_override_*` 配色白名单注入 + `/uploads` 改写 `_assets` |
| `render/site/article.go` + `tokens.go` | 文章详情区块渲染 + 主题色 token / `StylePreset` 体系（research 报告视觉系统） |
| `render/inlinestyle/inlinestyle.go` | 用 `x/net/html` 解析器给干净 HTML 注入行内 `style`（行距/段距/首行缩进/对齐/图距），让外发文章在无站点 CSS 的环境（媒体广场/富文本编辑器）仍可读 |

企业官网 SSR 数据流：

```
siterender handler
  → site.Engine.Render
    → 解析 page.layout 成 blocks → 拼 base.html
      → 灌主题 tokens 成 CSS 变量
        → rewriteAssetURLs 改写 /uploads → _assets
```

`engine.go` 的健壮性设计：**未注册的 block type 会渲成 HTML 注释而不是报错**，单个坏区块不会把整页拖挂。`_override_*` 走配色白名单注入，防止任意 CSS 注入。

`inlinestyle` 的存在意义：外发文章发到媒体广场或第三方富文本编辑器时没有站点 CSS，靠它把行距、首行缩进等排版"焊死"成行内 style。

> 坑（inlinestyle）：注入的样式值**禁止包含 `>` 和字面 `src="`**，否则各 publisher 的 `[^>]*` 图片正则会被截断。`inlinestyle` 只加 `style` 属性、不增删标签；遇到整页文档（含 DOCTYPE）直接原样返回不装点。当前只有 meiti / 百家号 / CSDN 三个出口存活，其余平台编辑器会物理剥掉 style 故 skip。

> 二开提示（新增 SSR 区块）：在 `render/site/templates/blocks/<type>.html` 加 partial，`NewEngine` 的 `ParseFS` 会自动加载；动态数据源在 `renderBlock` 的 switch 里预解析。未注册的 type 会安全降级为注释，不报错。

---

### 6.12 本章小结：扩展点速查

| 想做的事 | 落点 | 关键约束 |
|---|---|---|
| 接新 LLM 供应商 | `llm.New(...)` 直接用 | 须 OpenAI 兼容 `/v1/chat/completions`，不改 `infra/llm` |
| 接新自媒体平台 | 新建 `domain/platform/<x>` 实现 `Publisher` | 复用 `browser.NewProvider` + `inlinestyle`，零改 infra/browser，先读 playbook |
| 换内置 embedding 模型 | `embedder/assets.go` 改 `ModelName`+`ModelDim` | 两者同步 + 触发所有租户向量库重置 |
| 新增加密字段 | `crypto.EncryptWithAAD` + 专属 AAD | 不与 api_key/cookies 共用无 AAD 的 Encrypt |
| 新增带序号业务表 | `BeforeCreate` 调 `seqno.Assign` | 加 entity 常量 + 配回填迁移 |
| 新增 SSR 区块 | `render/site/templates/blocks/<type>.html` | 未注册 type 安全降级为注释 |
| 加可靠队列 | 替换 `queue.go` 三出口 | 生产/消费调用点不动 |

> 全层最容易踩的三个坑，最后再强调一遍：(1) 建浏览器 tab 不要用 browser 级 `Timeout()`+`CancelTimeout()`；(2) embedding 维度变了必须重建向量库，`ErrDimensionMismatch` 要识别成"重建提示"而非 5xx；(3) `infra/storage/` 是空目录，不是抽象包。

---

All facts verified. Now writing the chapter.

## 7. 数据库设计与迁移管理

本章面向首次接触本项目、需自行二次开发的研发团队，讲清三件事：**用什么连库、schema 怎么演进、二开时如何安全地加表/加字段**。整个数据访问与 schema 演进基座集中在 `server/internal/infra/db` 一个包内，逻辑很薄，但其中每一条约定几乎都对应着一次生产事故，请逐条照做。

### 7.1 技术选型与总体结构

| 维度 | 选型 | 说明 |
|---|---|---|
| 数据库 | MySQL 5.7+ | 全库锁定 5.7 兼容写法（用户变量回填、JSON 列需 5.7.8+）。`db.Open` 硬性只接受 `driver == "mysql"`，其它驱动直接报错 |
| ORM | gorm | 仅做数据访问，不用它建表/改表 |
| 迁移引擎 | golang-migrate/v4 | `source` 走 `iofs`（读 embed.FS），`driver` 走 mysql |
| 迁移分发 | `//go:embed migrations` | 全部迁移 SQL 编进二进制，客户机无需另带 SQL 文件 |

涉及的核心文件（活动目录，路径均相对 `server/`）：

```
internal/infra/db/
├── db.go            # gorm 连库（连接池 + 5s ping）/ Close
├── migrate.go       # golang-migrate 封装：AutoMigrate / RunMigrationsRaw / Status / Down / Force / ValidateSourceMigrations
├── embed.go         # //go:embed migrations，并暴露 MigrationsFS()
├── migrate_test.go  # 编译期/CI 守护：撞号、缺对、断号
└── migrations/      # 0001_*.up.sql / .down.sql … 0129_*（当前最高号 0129）
```

`db.Open`（见 `internal/infra/db/db.go`）的 `gorm.Config` 有四个关键项，二开时不要随意改：

```go
gorm.Open(mysql.Open(cfg.DSN), &gorm.Config{
    Logger:                                   gormlogger.Default.LogMode(gormlogger.Warn),
    DisableForeignKeyConstraintWhenMigrating: true,   // 不建外键约束，引用完整性全靠应用层
    PrepareStmt:                              true,    // 预编译语句缓存
    NowFunc: func() time.Time { return time.Now().Local() }, // 强制本地时区，与 dsn loc=Local 一致
})
```

- `DisableForeignKeyConstraintWhenMigrating=true`：**全库不建外键约束**。表间引用完整性由应用层（service 层）保证，迁移里也不要依赖 FK 级联删除/更新。
- `NowFunc` 强制 `time.Now().Local()`：必须与 dsn 的 `loc=Local` 配套。若部署机 TZ 未设（UTC 宿主机），时间会整体漂移——本项目的媒体同步 cron 就因此踩过时区坑，时间敏感逻辑务必确认宿主时区。
- 连接打开后有一个 **5 秒 ping 自检**，连不上立即返回错误，避免「假装启动成功」。

### 7.2 迁移命名规则与成对约束

每个版本必须恰好是 **一对** 文件：

```
NNNN_描述.up.sql      # 正向变更
NNNN_描述.down.sql    # 逆向回滚（必须可逆，或显式写成 no-op）
```

- `NNNN` 为 4 位零填充版本号（`0001` … `0129`）。`migrate_test.go` 用 `strconv.Atoi("0062")` 解析，**前导零安全**。
- `up`/`down` 必须成对。只有 up 缺 down（或反之）会让 `Up`/`Down` 行为异常，编译期测试会直接 `t.Errorf` 报出。
- 命名正则（来自 `migrate_test.go`）：`^(\d+)_.+\.(up|down)\.sql$`，不符合规范的文件名会被测试拦下。

`down.sql` 的写法按变更类型对应：

| up 做了什么 | down 应该 |
|---|---|
| `CREATE TABLE xxx` | `DROP TABLE IF EXISTS xxx` |
| `ALTER TABLE … ADD COLUMN col`（+ `ADD KEY`） | `ALTER TABLE … DROP COLUMN col`（+ `DROP KEY`） |
| 纯数据回填 UPDATE | 可逆则反向 UPDATE；不可逆/无必要则写成显式 no-op（如 `SELECT 1;`） |

### 7.3 迁移如何被执行（三条入口）

迁移在三个不同场景被触发，全部收敛到 `migrate.go`：

| 场景 | 入口函数 | DB 句柄 | 触发时机 |
|---|---|---|---|
| 已装态启动 | `db.AutoMigrate(gdb)` | gorm `*gorm.DB` | 进程每次启动，`app.New` 连库后无条件调用 |
| 安装向导 | `db.RunMigrationsRaw(sqlDB)` | 裸 `*sql.DB` | 首次装机，安装向导用裸连接避免依赖 gorm |
| 打包前校验 | `db.ValidateSourceMigrations(sourceDir)` | 无（只解析磁盘） | 中心现编现打 node 发布包，`go build` 之前 fail-fast |

两个执行入口本质都是 `m.Up()`，并且都忽略 `migrate.ErrNoChange`：

```go
// migrate.go：已装态启动
func AutoMigrate(gdb *gorm.DB) error {
    m, err := newMigrate(gdb)
    if err != nil { return err }
    if err := m.Up(); err != nil && !errors.Is(err, migrate.ErrNoChange) {
        return fmt.Errorf("migrate up: %w", err)
    }
    return nil
}
```

> **关键结论：新迁移随新二进制部署即自动生效。** `app.New` 在连库后会无条件跑 `AutoMigrate` 把所有 pending migration 一路 `Up` 到最新，已装态无需任何手动执行步骤。客户升级 = 替换二进制 + 重启进程。

启动迁移完整链路：

```
app.New → db.Open(连库 + 5s ping) → db.AutoMigrate(gdb)
        → newMigrate → iofs(embed.FS) + mysql driver → m.Up()(ErrNoChange 忽略)
        → 失败则 Close 回滚并返回 error（进程不带病启动）
```

`migrate.go` 还暴露了运维兜底函数 `Status`（返回 version + dirty）、`Down(n)`（回退 N 步）、`Force(ver)`（强制设版本清 dirty）。**注意：这三个函数已写好，但 `cmd/geoctl/main.go` 目前只注册了 `version` 与 `convert-from-node` 两个子命令，`migrate up/down/status/force` 仍停留在文件头注释里、尚未接线。** 出现 dirty 态时当前没有现成 CLI，需直接调库或临时接线（见 7.8）。

### 7.4 建表规范（0001 初始 schema 的约定）

`internal/infra/db/migrations/0001_initial_schema.up.sql` 的文件头列出了全局建表规范，新建任何表都应照此办理：

```sql
CREATE TABLE `xxx` (
  `id`         BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  `tenant_id`  BIGINT UNSIGNED NOT NULL,           -- 业务表必带（除 organizations）
  ...
  `created_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  `updated_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
  `deleted_at` TIMESTAMP NULL DEFAULT NULL,         -- 软删表才加
  PRIMARY KEY (`id`),
  KEY `idx_tenant_xxx` (`tenant_id`, ...)           -- 索引一般以 tenant_id 打头
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci COMMENT='...';
```

约定要点：

| 项 | 规范 |
|---|---|
| 主键 | `BIGINT UNSIGNED AUTO_INCREMENT`，全局自增 |
| 字符集 | `utf8mb4` / `utf8mb4_unicode_ci`，引擎 `InnoDB` |
| 时间 | `TIMESTAMP DEFAULT CURRENT_TIMESTAMP`（`updated_at` 加 `ON UPDATE`） |
| 多租户 | 业务表都带 `tenant_id`：`0` = 平台级（超管/系统默认池/系统模板），`>0` = 企业级。`knowledge_items` 等部分表明确不允许 0 |
| 加密字段 | 命名 `*_cipher`，内容为 `base64(nonce‖ct‖tag)`（AES-256-GCM，配合 AAD 域分隔，详见加密章） |
| 软删 | 关键表用 `deleted_at`；普通表硬删 |
| JSON 列 | 需 MySQL 5.7.8+ |

**软删 + 活跃唯一约束（哑约束坑）**：关键表的唯一键常做成复合 UK 含 `deleted_at`，例如 `uk_name_alive(name, deleted_at)`。意图是「未删的同名去重、软删后可重用同名」。但 MySQL 唯一索引中 **NULL 不参与重复判定**，活跃行 `deleted_at = NULL`，所以该约束对活跃行实际**不强制唯一**——即同名活跃账号在 DB 层可以重复插入。**真正的唯一性必须靠应用层 Create 预检兜底**，不要以为有了 UK 就万事大吉。

### 7.5 多租户与 tenant_id 铁律

业务表统一带 `tenant_id`，这是整套权限隔离的地基。二开时务必遵守：

1. **除 `organizations` 外所有业务表带 `tenant_id`**，索引以 `tenant_id` 打头（`idx_tenant_*`）。
2. **handler 一律用 JWT `claims.TenantID` 覆盖请求体里的 `tenant_id`**，绝不信任前端传入的租户标识。这是防越权的根线，新写 handler 必须照做。
3. `tenant_id = 0` 是平台级特殊值（系统默认池、系统模板、超管资源）。回填类迁移一律带 `WHERE tenant_id > 0`，原因见 7.6。

### 7.6 每租户展示序号 seq_no（0090 机制）

业务主键 `id` 全局自增，企业在列表里看到的是 `10001/10023…`（跨企业共用），而不是「本企业第 1/2/3 条」。`0090_tenant_seq_no` 引入了**每租户独立递增的展示序号** `seq_no`。

结构（见 `internal/infra/db/migrations/0090_tenant_seq_no.up.sql`）：

- 新建计数器表 `tenant_seq_counters(tenant_id, entity)` → `seq`，主键 `(tenant_id, entity)`，`entity` 串恒等于业务表名。
- 各业务表加 `seq_no BIGINT UNSIGNED NOT NULL DEFAULT 0` 列 + **非唯一索引** `idx_tenant_seq(tenant_id, seq_no)`。

> **为什么用非唯一索引？** `seq_no` 是装饰性字段。node 数据迁移工具会批量复制行，若用唯一键且复制路径未带 `seq_no` 会撞键。宁可容忍极端情况下重号，也不让插入硬失败。**业务/外键/API/路由一律用全局 `id`，绝不用 `seq_no`。**

分配逻辑在 `internal/pkg/seqno/seqno.go`，靠 `LAST_INSERT_ID` upsert 串行化保证不重号：

```go
// seqno.Next 的核心 SQL
INSERT INTO `tenant_seq_counters` (`tenant_id`, `entity`, `seq`)
  VALUES (?, ?, LAST_INSERT_ID(1))
  ON DUPLICATE KEY UPDATE `seq` = LAST_INSERT_ID(`seq` + 1);
SELECT LAST_INSERT_ID();
```

原理：upsert 命中计数器行时持有该行排它锁直到事务提交，同租户并发插入被串行化 → 不重号；`LAST_INSERT_ID(expr)` 把会话变量置为 `expr` 并返回；`SELECT LAST_INSERT_ID()` 在同一连接读回本次分配值。GORM 默认把单条 `Create` 包在事务里，`BeforeCreate` 收到的 `tx` 就是该事务，`Exec` 与随后的 `Raw` 跑在同一连接，所以读到的就是本次值。

在 model 的 `BeforeCreate` 钩子里调用 `seqno.Assign`（范例见 `internal/domain/article/service.go`）：

```go
func (a *Article) BeforeCreate(tx *gorm.DB) error {
    return seqno.Assign(tx, &a.SeqNo, a.TenantID, seqno.EntityArticles)
}
```

`Assign` 是便捷封装：**仅当 `*cur == 0` 且 `tenantID > 0` 时才分配**，否则静默跳过（系统模板 `tenant_id=0` 的 `seq_no` 留 0，前端显示「—」）。

**5.7 回填写法**：0090 用「同一语句内读写用户变量 + `ORDER BY`」按 `(tenant_id, id)` 升序逐行编号：

```sql
SET @tid := NULL; SET @sq := 0;
UPDATE `articles`
  SET `seq_no` = (CASE WHEN @tid = `tenant_id` THEN @sq := @sq + 1
                       WHEN @tid := `tenant_id` THEN @sq := 1 END)
  WHERE `tenant_id` > 0
  ORDER BY `tenant_id`, `id`;
```

这里 `WHERE tenant_id > 0` 不可省：若有脏数据 `tenant_id=0`，`@tid := 0` 为假值会让 CASE 落空返回 NULL，写入 `NOT NULL` 的 `seq_no` 会触发 1048 让整条迁移失败。该用户变量写法在 5.7 配合 `ORDER BY` 可靠，**8.0 已废弃**（本库锁 5.7）。

### 7.7 产物 vs 源：release/source 不是构建源

这是本项目最易踩的坑，务必记牢：

- **唯一真源**：`server/internal/infra/db/migrations`（活动目录）。
- **打包产物**：`server/release/source/internal/infra/db/migrations` 是 `deploy.ps1` 从活动 `server/internal` **重新生成**的打包输入，不是手改源。repo 里的 `release/source` 可能是陈旧快照。

**改 Go 代码 / SQL 迁移只改活动 `server/`，绝不手动双写 `release/source`。** 否则会出现两边不一致、陈旧覆盖新改的诡异问题。

`tar` 覆盖式升级**不删旧文件**——旧版本残留的迁移会成为「孤儿」与新迁移撞号（与 dist bundle 体积膨胀同根）。防线有两道，都在打包阶段：

- `db.ValidateSourceMigrations(sourceDir)`：`go build` 前用 golang-migrate 自家 `iofs` 解析器**预演**一遍 `source/` 的迁移集，撞号直接 fail-fast，把问题暴露在「打包时」而非「客户装机时」。
- `pruneStaleEmbedAssets`（见 `internal/domain/node/release.go`）：按 `.distfiles` 清单清陈旧 bundle。

### 7.8 已知陷阱（gotchas）

| 陷阱 | 后果与处理 |
|---|---|
| **撞号（致命）** | 同 `version+direction` 出现两次，golang-migrate 在 `iofs` 解析阶段（连库之前）就报 `duplicate migration file`，**安装向导整体起不来**；一旦编进二进制必须重打包才能修。真实事故：0062 撞号。改名/新增迁移前**先 `ls` 确认最高号**，新号严格大于最高号 |
| **断号（不致命但警惕）** | 本项目约定连续递增，实测存在 0081 缺失（0080→0082，当前共 128 个 up.sql 但最高号 0129）。golang-migrate 不强制连续，`migrate_test` 仅 `t.Logf` 告警不 fail。但 golang-migrate **会跳过更低号**——误用已被跳过的低号，该迁移将永不执行 |
| **dsn 必须 `multiStatements=true`** | 迁移文件常含多语句（0090 单文件几十条），启动 AutoMigrate 与安装向导都依赖。`install.writeConfig` 强制写入，并强制显式 collation 防中文 Error 1366 |
| **MySQL 5.7 兼容** | 回填用「同语句内读写用户变量 + ORDER BY」（8.0 废弃）；`MEDIUMTEXT`/`TEXT` 列**不能写 DEFAULT 字面量**（如 `cookies_cipher` 写 `NOT NULL`，由应用层填空串）；JSON 列需 5.7.8+ |
| **软删 UK 是哑约束** | `uk_xxx_alive(field, deleted_at)` 对活跃行实际不去重，需应用层 Create 预检 |
| **geoctl migrate 未接线** | dirty 态/手动回退目前无现成 CLI；`Down/Force/Status` 已写但 `cmd/geoctl` 未注册，需直接调库 |
| **不建外键** | `DisableForeignKeyConstraintWhenMigrating=true`，引用完整性全靠应用层，迁移别依赖 FK 级联 |
| **NowFunc 本地时区** | UTC 宿主机会让时间敏感逻辑漂移，部署须确认 TZ |

### 7.9 二开提示 / 扩展点

**安全新增一张表**

1. 在活动目录 `server/internal/infra/db/migrations` **先 `ls` 看当前最高号**（现为 0129），新号严格 = 最高号 + 1（即 0130），绝不复用/跳号撞已存在号。
2. 建 `0130_xxx.up.sql`：遵循 0001 规范（`id BIGINT UNSIGNED AUTO_INCREMENT` 主键、`ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci`、业务表带 `tenant_id` + `idx_tenant_*`、软删表加 `deleted_at` + 复合 UK 含 `deleted_at`、加密列命名 `*_cipher`、JSON 列需 5.7.8+）。
3. 建 `0130_xxx.down.sql`：`DROP TABLE IF EXISTS xxx`。
4. 跑 `go test ./internal/infra/db`（在 `server/` 目录下）让 `migrate_test` 校验成对 + 无撞号。
5. 启动即 AutoMigrate 自动建表，无需手动执行。
6. **不要手动改 `release/source`**（由 `deploy.ps1` 重生成）。

**安全新增一个字段**

1. 同样取最高号 + 1 建迁移对。
2. up：`ALTER TABLE xxx ADD COLUMN col TYPE NOT NULL DEFAULT <值>`。`NOT NULL` 必给 `DEFAULT`，否则存量行报错；`MEDIUMTEXT`/`TEXT` 不支持 DEFAULT 字面量，写 `NOT NULL` 由应用层写空串。需索引则同句 `ADD KEY`。
3. down：`ALTER TABLE xxx DROP COLUMN col`（+ `DROP KEY`）。
4. 若字段需回填，参考 0090 的 5.7 用户变量写法，且一律带 `WHERE tenant_id > 0`。

**新业务表要带 seq_no**

1. 在 `internal/pkg/seqno/seqno.go` 加 `EntityXxx` 常量（值 = 表名）并加入 `AllEntities`（后者供 node 数据迁移后回种计数器）。
2. 迁移里给表加 `seq_no` 列 + 非唯一 `idx_tenant_seq(tenant_id, seq_no)`。
3. 在 model 实现 `BeforeCreate(tx)` 调 `seqno.Assign(tx, &m.SeqNo, m.TenantID, seqno.EntityXxx)`。

**纯回填 / 数据修复迁移**

- 参考 0100（范围明确的一次性 UPDATE；裸 SQL 绕过 GORM 软删，须显式 `deleted_at IS NULL`）与 0125（纯标签更新不改金额、down 可逆）。
- 回填须明确 `WHERE` 范围与不变量，避免越级/回退。**涉及金额/计费的迁移尤其谨慎**：本项目计费铁律要求扣费与退费成对、退款幂等双账本，回填脚本不要单方面改动金额列。

**与计费相关的提醒**：若新增的是「可计费动作」相关表/字段，记住——新动作必须先配种子价，否则等于白送；扣费与退费必须成对实现。schema 只是载体，计费不变量在 service 层落地（详见计费章）。

---

## 8. 鉴权、多租户与中心/节点/代理联邦

本章面向第一次接触本项目源码、准备据此二次开发的研发团队，系统讲清三件互相咬合的事：**谁在登录（三角色 / 五角色枚举）**、**会话怎么承载（四端 token / cookie / 路由）**、**数据怎么收口（tenant_id 双层收口）**，最后用一张图说明**中心 — 节点 — 代理**之间的数据流与计费流。读完本章，你应当能安全地新增一个端点、一个角色、一个逐企业开关，或一个节点联邦能力，而不破坏既有的越权与计费护栏。

> 本章涉及的关键源码（引用以代码为准）：
> `server/internal/pkg/jwt/jwt.go`、`server/internal/app/middleware/auth.go`、`server/internal/app/middleware/tenant_gate.go`、`server/internal/app/middleware/node_license.go`、`server/internal/app/middleware/cert.go`、`server/internal/domain/auth/service.go`、`server/internal/domain/node/client.go`、`server/internal/domain/node/service.go`、`server/internal/domain/tenant/service.go`、`server/internal/app/handlers/impersonate.go`、`server/internal/app/handlers/node_impersonate.go`、`server/internal/app/handlers/node.go`、`server/internal/app/app.go`。

### 8.1 角色模型：用户口径三角色，代码口径五角色

用户口径上系统讲“三角色”：平台超管、企业管理员、企业成员。代码在此基础上把**代理域**也建模成租户里的角色，于是 `jwt.Role` 共有五个合法值（`Role.Valid()` 校验）：

| 枚举值 | 所属域 | 典型入口 | `tenant_id` 取值 | 说明 |
| --- | --- | --- | --- | --- |
| `super_admin` | 平台域 | admin | `0`（平台级） | 全平台管理、签发节点 license、代入任意端 |
| `org_admin` | 企业域 | portal | `>0` | 企业管理员 |
| `org_user` | 企业域 | portal | `>0` | 企业成员 |
| `agent_admin` | 代理域 | agent | `>0`（该代理租户 id） | 代理管理员（分销加价） |
| `agent_user` | 代理域 | agent | `>0` | 代理成员 |

两条要点：

- **`super_admin` 的 `tenant_id=0`**，并且**不经过 TenantGate**（它走 `/admin` 组）。这是后面最常踩的坑：给超管加端点千万别误挂到 portal/agent 组，否则 TenantGate 会因 `TenantID<=0` 直接返回 `403 no_tenant`。
- **代入（impersonate）不引入新角色**。代入时沿用“被代入身份的角色”跑业务，只在 claim 里加一个 `imp`（代入者 uid）字段做横幅展示与审计。详见 8.6。

代理（`org_type=agent`）本质上是中心里一类特殊租户，而不是独立系统；企业（`org_type=enterprise`）归属于某个代理（`parent_agent_id`）或归属中心（`parent_agent_id=0`）。租户模型见 `tenant/service.go` 的 `organizations` 表，关键列：`org_type`、`parent_agent_id`、`status`、`service_expires_at`、`migration_status`、`cert_status` 以及一众逐企业开关。

### 8.2 JWT 结构与签发

会话用**单一 HS256 JWT** 承载，定义在 `pkg/jwt/jwt.go` 的 `GeoClaims`：

| Claim | 含义 | 备注 |
| --- | --- | --- |
| `uid` (`UserID`) | 用户 id | 同时写入标准 `Subject` |
| `tid` (`TenantID`) | 租户 id | 超管为 0 |
| `role` | 五角色之一 | `Role(claims.Role).Valid()` 守卫 |
| `imp` (`Impersonator`) | 代入者 uid | 非代入会话为空 |

签发与校验要点（均以代码为准）：

- `Sign(uid, tid, role, ttl)` 普通签发；`SignImpersonated(...)` 在 claim 里写入 `imp`；`Parse(token)` 验签。
- 单一 secret、固定 `Issuer`、`Subject=uid`；`Parse` 使用 `WithValidMethods` 锁定签名算法，**防 alg 混淆攻击**（拒绝 `none`/非对称伪造）。
- TTL 分端配置：admin 用更短的 `adminTTL`；代入临时 token TTL 短（约 2h）。

```go
// 形态示意，以 pkg/jwt/jwt.go 为准
type GeoClaims struct {
    UserID       int64  `json:"uid"`
    TenantID     int64  `json:"tid"`
    Role         string `json:"role"` // 存字符串;校验时 cast 为 jwt.Role 调 Valid()
    Impersonator int64  `json:"imp,omitempty"`
    jwt.RegisteredClaims
}
```

> 注意：`Role` 字段在 claim 里以 `string` 落盘/解析，**不是** typed 的 `jwt.Role`；签发时由 `string(role)` 写入，校验时再 cast 回枚举调用其 `Valid()`，例如 `Parse` 里的 `Role(claims.Role).Valid()`。二开取角色做判断时务必显式转换（`jwt.Role(claims.Role)`），不要假设字段已是 typed 枚举。

### 8.3 四端 token / cookie / 路由前缀

四个前端入口各自独立 cookie 名与路由前缀，互不串台。这是域边界的第一道物理隔离。

| 端 | Cookie 名 | 路由前缀 | 允许角色 | 中间件链 |
| --- | --- | --- | --- | --- |
| admin | `geo_admin_token` | `/api/v1/admin/*` | `super_admin` | Auth(AllowRoles) |
| portal | `geo_portal_token` | `/api/v1/portal/*` | `org_admin` + `org_user` | Auth → TenantGate(enterprise)（→CertGate 按需） |
| agent | `geo_agent_token` | `/api/v1/agent/*` | `agent_admin` + `agent_user` | Auth → TenantGate(agent)；**节点上不挂载，一律 404** |
| node | 无 cookie，用 HTTP 头 `X-Node-License` | `/api/v1/node/*` | 节点联邦 | NodeLicense（aiG 代理组叠 NodeRateLimit） |

cookie 常量与提取逻辑在 `middleware/auth.go`：`CookieAdmin/CookiePortal/CookieAgent`；`extractToken` **优先读 cookie，回落 `Authorization: Bearer`**。登录/登出端点位于 `/api/v1/public/{admin,portal,agent}/{login,logout}`。路由总装见 `app/app.go`。

> 注意：agent 组在**节点形态**下不挂载（节点是某代理的私有化部署，没有“代理控制台”），访问一律 404。这是“节点彻底像代理端但锁中心专属功能”的一部分。

### 8.4 鉴权中间件链：Auth → TenantGate →（CertGate）

每个受保护请求按顺序穿过中间件链（`app.go` 装配）：

1. **`middleware.Auth`**（`auth.go`）：
   - `extractToken`（cookie 优先，回落 Bearer）→ `Svc.Parse` 验签 → 查 Redis 黑名单 `IsBlacklisted`（登出即时失效）→ `AllowRoles` 角色门（不匹配 403）→ `c.Set` 写入 claims（`ContextKeyClaims=geo_claims`）。
   - 业务侧用 `MustClaims(c)` 取回 claims。
   - **容错策略**：Redis 故障时 `IsBlacklisted` 大多 fail-open 放行，保证业务不被中间件拖死（安全关键路径例外，见 8.6）。

2. **`middleware.TenantGate`**（`tenant_gate.go`，仅 portal/agent 组）：在 Auth 之后校验
   - `claims.TenantID > 0`（否则 `403 no_tenant`）；
   - 租户存在（`Get(tid)`）；
   - `org_type` 与入口匹配（portal 期望 `enterprise`，agent 期望 `agent`），不匹配返回 `wrong_tenant_type`——**防止持企业角色 token 落到代理租户、或反之而绕过域边界**；
   - `status=1` 未停用；
   - `migration_status` 未迁出（已迁出节点的企业拒登，中心只读归档，见 8.8）；
   - `service_expires_at` 未过期（`Expired()`）。
   - **super_admin 不经此门**（走 `/admin`）。

3. **`middleware.CertVerifiedGate`**（`cert.go`，按需挂在对外发布/投放类路由）：要求租户 `cert_status=verified`，否则 `403 cert_unverified`，与服务层 `tenant.ErrCertUnverified` 同语义。未认证企业可生成文章，但不能自动对外发布/投放、不能跑 AI 测评。

### 8.5 tenant_id 强制收口的两个位置（核心安全不变量）

多租户隔离不能只靠中间件，必须**中间件 + handler 双层**。

**位置一 —— 中间件 TenantGate（粗粒度门禁）**：保证“这张 token 对应的租户合法、类别匹配、未停用/未到期/未迁出”，但它**不知道**具体查询访问了哪一行数据。

**位置二 —— handler 层 WHERE 收口（细粒度）**：每个业务查询必须用 `claims.TenantID` 收口。

- 企业端：`WHERE tenant_id = claims.TenantID`。
- 代理端：在上面基础上**再叠** `parent_agent_id == cl.TenantID`（如 `agent_article.go` 的 `AgentTenantID`、`impersonate.go` 的 `DoCustomer` 越权护栏），保证代理只能看/改自己旗下企业。
- 节点联邦端：用 `NodeAgentTenantID(c)`（由 X-Node-License 解析，**节点无法伪造**）做收口，杜绝 A 节点拉 B 代理的数据或改他人配置。

```go
// 反例（危险）：信任请求体里的 tenant_id
db.Where("tenant_id = ?", req.TenantID).Find(&rows)

// 正例：一律以 claims 为准
cl := middleware.MustClaims(c)
db.Where("tenant_id = ?", cl.TenantID).Find(&rows)
// 代理端再叠归属
db.Where("tenant_id = ? AND parent_agent_id = ?", targetID, cl.TenantID)
```

**入口归属隔离 `EnforceEntrance`**（`auth/service.go`）：portal 登录时按访问 `host` 解析 `EntranceAgentID`（命中代理白标域=该代理 id，中心域=0）。开启后超管直属企业（`parent_agent_id=0`）只能走中心、代理旗下企业只能走该代理域名；查不到组织**不 fail-open，直接拒**。灰度降级：代理尚未配置可解析入口时，其客户暂允许走中心（`agentHasEntrance` 回调判定）。默认关闭以便安全灰度上线。

### 8.6 impersonate（代入）三形态

代入统一在 `handlers/impersonate.go`（中心）与 `handlers/node_impersonate.go`（节点），不新增角色，只加 `imp` claim。

| 形态 | 入口 | 行为 | 越权护栏 |
| --- | --- | --- | --- |
| 超管代入企业 | `Do` | 本地签 **portal token**（`imp`=超管 uid），写 `geo_portal_token` | 超管全域可代入 |
| 代理代入旗下企业 | `DoCustomer` | 签 portal token（`imp`=代理 uid） | 校验 `parent_agent_id == cl.TenantID`，越权拒绝 |
| 超管代入代理端 | `DoAgent` | 分两种部署形态（见下） | — |

`DoAgent` 按代理部署形态分流（用 `node.ActiveLicenseForAgent` 判定）：

- **中心托管代理**：中心本地签 **agent token**，跳 `/agent/`。
- **节点独立部署代理**：中心不能直接签节点会话（节点不信任中心签的 JWT），改走一次性 ticket：
  1. 中心把 `ticket → tenant_id` 写入 Redis（2 分钟 TTL），返回节点外链；
  2. 浏览器跳节点 `node_impersonate.Enter`；
  3. 节点经 `FedClient.RedeemImpersonate` 回中心兑换；
  4. 中心 `Rdb.GetDel` **原子一次性**取出并校验 `agentID == NodeAgentTenantID(c)`（防 A 节点兑换发给 B 代理的票，杜绝跨节点重放/越权）；
  5. 校验通过后，**节点用自己的 JWT secret 本地签 `super_admin` 会话**，写 `geo_admin_token` 跳 `/admin/`。

> 安全关键：`RedeemImpersonate` 路径上若 `Rdb` 为 nil 直接 503 **不放行**（与其它 Redis fail-open 路径相反）。这是一条刻意的“安全优先”例外。

### 8.7 X-Node-License 联邦鉴权

节点是某代理的私有化二进制，通过 `X-Node-License` 头联邦回中心。

- **中心侧授权服务**（`node/service.go`）：
  - `Issue`：库里**只存 license 的 SHA256 哈希**，明文仅在签发时返回一次；签发即开该代理 `node_deploy_enabled=1`。license 只能签给 `org_type=agent`。
  - `Authenticate`：哈希后比对，校验 `active` + 未过期，记录回连；通过则注入 `node_agent_tenant_id`/`node_license_id` 到 ctx。
  - `Revoke`：吊销；若该代理无其它有效 license 则自动关 `node_deploy_enabled`。
  - `UpdateBaseURL`：**必须校验 scheme（仅 http/https）**，防节点自报 `javascript:`/`data:` 恶意外链被当可信链接下发给超管浏览器。
- **中间件**（`middleware/node_license.go`）：`NodeLicense` 校验头并注入 ctx，`NodeAgentTenantID()/NodeLicenseID()` 取值；`NodeRateLimit` 按所属代理做固定窗口限流，防节点白嫖中心 LLM key（限流失败 fail-open 放行，保业务）。
- **节点侧联邦客户端**（`node/client.go`）：`FedClient` 所有请求带 `X-Node-License` 打到 `/api/v1/node/*`。`compiledCentralAPI`/`compiledMode` 由编译期 `ldflags` 固化——**节点 config 不可翻转中心地址与运行形态**。`doIdempotent` 对传输层错误/5xx 做有限重试（依赖中心按 `ref` 幂等）。封装了 `ConsumeCredit/PublishMedia/Refund/Recharge/AllocateToCustomer/Convert/FetchPricing/RedeemImpersonate` 等。

### 8.8 中心 — 节点 — 代理：数据与计费流转图

**三层关系一句话**：中心（平台 `www.yxjai.cn`）托管全部数据与供应商密钥；代理是中心内一类租户，做分销加价；节点是某代理的私有化部署，经 `X-Node-License` 联邦回中心。

**铁律**：密钥/底价**绝不下发节点**；节点 AI/媒体调用**实时代理回中心、用中心 key 履约**；计费一律回中心按 `refType` 幂等扣预扣池；节点退款须本地 + 中心**双账本**各冲销一次。

```
                          ┌──────────────────────────────────────────────┐
                          │                 中心 (平台 www.yxjai.cn)        │
                          │  · 全部租户数据 / organizations / 计费预扣池     │
                          │  · 供应商密钥(LLM/媒体) —— 绝不下发              │
                          │  · 节点 license 授权 (只存 SHA256)              │
                          │  /api/v1/node/*  ← NodeLicense + NodeRateLimit  │
                          └───────▲───────────────▲────────────────▲───────┘
                                  │               │                │
              ┌───────── X-Node-License (节点联邦, 编译期固化中心地址) ───────┐
              │                                                              │
   AI/媒体履约│           计费回中心(refType=node{lic}:{action})  代入ticket │
   (中心key)  │           退款双账本 / 拉底价 / 账户开关                       │
              │                                                              │
   ┌──────────┴──────────┐                                       ┌──────────┴──────────┐
   │     节点 A (代理X私有化)│  …(多节点, 各自 license)…            │   中心托管代理 Y      │
   │  geo-server 独立二进制 │                                       │ org_type=agent 租户   │
   │  本地客户账册 + 本地加价│                                       │ agent-web 控制台      │
   │  本地 JWT secret 签会话 │                                       │ /api/v1/agent/*       │
   └──────────┬──────────┘                                       └──────────┬──────────┘
              │ 本地客户 (node 内企业)                                        │ 旗下企业 (parent_agent_id=Y)
              ▼                                                              ▼
        企业/客户 (portal)                                              企业 (portal /api/v1/portal/*)
```

**典型流转链路**：

1. **登录**：`POST /api/v1/public/{channel}/login` → `auth.Login`（email 小写归一 → `GetByEmail` → `VerifyPassword` → 按 channel 校验角色 → portal 再做入口归属隔离）→ `signer.Sign(uid,tid,role,ttl)` → 写对应 HttpOnly cookie。凭据失败统一文案，防账号枚举。

2. **每请求鉴权**：路由组 `Auth`（取 token → `Parse` 验签 → 查黑名单 → 角色门 → set claims）→ `TenantGate`（存在/类别/状态/迁移/到期）→ handler `MustClaims` 按 tid 收口。

3. **节点 AI 履约**：节点 `FedClient.PostAI/LLMStream`（带 license）→ 中心 `/api/v1/node/llm/*` 经 `NodeLicense + NodeRateLimit` → `NodeFedHandler` 用中心 LLM 池（中心 key）执行 → 结果回节点。**密钥从不下发**。

4. **节点计费回中心**：节点生成/发文后 `FedClient.ConsumeCredit/PublishMedia`（`doIdempotent` 重试）→ 中心 `refType=node{licenseID}:{action}` → `Pricing.ChargeNode*` 扣该代理预扣池（不足返 402）。`refType` 带 `action` 形成**独立命名空间**，防各表自增 id 撞桶导致退款错配。

5. **节点退款双账本**：`RefundByRef = refundLocalByRef + fed.Refund`——本地客户（钱包/算力，二者互斥）冲销一次 + 中心 `RefundNodeConsume` 退预扣池并回收已结差价利润一次，两边各自幂等。只退一边会造成“钱漏/钱多”。

6. **数据迁移到节点**：节点 `FedClient.ListMigratableTenants/ExportTenants`（带 license，约束 `parent_agent_id == license 代理`）→ 导入对账通过 → `MarkMigrated` → 中心置 `migration_status=migrated`，TenantGate 此后拒该企业登录，中心转只读归档。

### 8.9 二开提示 / 扩展点（含必踩坑清单）

**新增前端域 / 角色**
- 在 `jwt.Role` 加枚举并改 `Valid()`；`auth.Login` 的 channel switch 加角色守卫；`app.go` 加路由组（**独立 cookie 名** + `Auth(AllowRoles)` + 对应 `TenantGate(org_type)`）。
- 切忌复用既有 cookie 名，否则跨域 token 互通，域隔离失效。

**新增 portal/agent 业务端点**
- 必须 `MustClaims` 取 claims，并以 `claims.TenantID` 收口查询；代理端再叠 `parent_agent_id == cl.TenantID`。
- 对外发布/投放类记得挂 `CertVerifiedGate`，或在服务层调 `EnsureCertVerified`。
- 给 `super_admin` 的端点务必挂 `/admin` 组——挂到 portal/agent 会被 TenantGate 因 `TenantID<=0` 403。

**新增节点联邦计费端点**
- `refType` 必须带 `action`，形成 `node{licenseID}:{action}` 独立命名空间（否则撞桶 → 退款错配，已有历史钱漏教训）。
- 可计费 action 必须进 `isBillableAction` 白名单（防未知 action 骗 0 价）；新动作必须有种子价，否则白送（见 MEMORY 铁律）。
- 用 `doIdempotent` 必须保证中心侧按 `ref` 幂等。

**新增逐企业开关**
- 加 `organizations` 列必须配 golang-migrate 迁移文件（**非 gorm AutoMigrate**）；代理能力位放在 `org_type=agent` 行（如 `selfmedia_agent_enabled`/`dashboard_fabrication_allowed`）。
- 节点经 `FedClient.Account` 拉中心权威值，**拉取失败一律 fail-closed 当未授权**。

**节点新增“拉中心数据”能力**
- 走 `FedClient.do(GET /api/v1/node/...)`，中心 handler 用 `NodeAgentTenantID(c)` 收口归属。
- `node` 包不能反向依赖业务包；返回值用 `out any` 由 app/handler 层解码，避免 import 环。

**容错策略一致性（务必区分）**
- Redis 黑名单 / 限流 / 普通 ticket 故障：大多 fail-open 放行，保业务不卡死。
- **安全关键路径例外**：`RedeemImpersonate` 在 `Rdb` 为 nil 时直接 503 不放行；ticket 兑换必须 `GetDel` 原子一次性 + 校验 `agentID == NodeAgentTenantID(c)`。
- `UpdateBaseURL` 必须校验 scheme（仅 http/https），防恶意外链下发到超管浏览器。

**其它易错点**
- 节点上中心签的 JWT 不被信任：节点用自己的 secret 本地签会话（`NodeImpersonate` 即如此）；中心地址/运行形态编译期 `ldflags` 固化，节点 config 不可翻转。
- license 明文只在 `Issue` 返回一次，库里只存 SHA256，DB 泄露无法还原。
- 代入不清除 admin cookie，代入后仍可回 `/admin`；临时 token TTL 短。

---

## 9. 配置、安装向导与启动流程

本章面向首次接触本系统、需要自行部署与二次开发的研发团队，讲清楚 geo-server 这枚"单二进制双模式"应用是如何被拉起、如何完成首次安装、配置文件由谁生成、以及安装后如何自重启。所有结论均以 `server/cmd/geo-server/main.go`、`server/internal/config/config.go`、`server/internal/domain/install/` 与 `server/internal/app/` 下的实际代码为准。

### 9.1 一张图看懂启动全过程

geo-server 是**同一枚二进制、两种运行模式**：

```
main()  (server/cmd/geo-server/main.go)
  │
  ├─ flag 解析(--config / --version)
  ├─ config.Load(configPath)         # 文件不存在 → 返回 Default(),不报错
  ├─ logger.New(...)
  ├─ embedder.RunWorkerIfFlagged()   # 带 --embed-worker 则进 worker 循环并 return
  ├─ app.SetAdminFS / SetPortalFS / SetAgentFS   # 把 //go:embed 的 SPA 注入 app 包
  │
  └─ isInstalled()  ── configs/install.lock 是否存在?
        ├─ 否 → runInstallMode()   未装态:只挂安装向导 API + SPA,不连 DB/Redis
        └─ 是 → runFullMode()      已装态:app.New() 连库 + 跑迁移 + 装配全部业务
```

判定函数极简，**只看本机文件、不查数据库**（`main.go` 的 `isInstalled()`）：

```go
func isInstalled() bool {
	abs, _ := filepath.Abs(install.InstallLockFile) // configs/install.lock
	info, err := os.Stat(abs)
	return err == nil && !info.IsDir()
}
```

这样设计的好处是：同一个二进制可以反复分发，是否"已装"完全取决于落在工作目录下的那个标记文件，与镜像本身无关。

> 坑：`install.lock` 是**相对工作目录**的路径（`configs/install.lock`，见 `install/const.go`）。启动进程时必须在正确的 cwd 下（部署脚本通常 `cd` 到安装根目录再拉起），否则会把"已装"误判成"未装"，重新弹出安装向导。

### 9.2 install.lock：唯一的模式开关

`install.lock` 是安装流程的**最后一步**写入的（`service.go` 的 `writeLock`，权限 `0600`），内容是纯文本：

```
version: <版本号>
tag: <构建 tag>
installed_at: <RFC3339 时间>
admin_username: <超管用户名>
site_url: <站点 URL>
```

关于它有几条必须记住的事实：

| 事实 | 说明 |
|------|------|
| 它是唯一的"已装/未装"切换开关 | 删掉它即回到安装向导界面 |
| 但删它**不等于卸载** | 数据库里的 `setup_state.installed=1` 与超管账号仍在 |
| 因此删 lock 后重跑安装会失败 | `Service.Run()` 开头先 `s.Installed()`，handler 的 `run` 命中已装会直接返回 `409 already installed`；即便绕过，建超管也会因 `username` 唯一冲突报错 |
| 节点→中心升级用 `writeConvertLock` | `admin_username` 占位为 `(converted-from-node)`，因为复用既有库的超管 |

### 9.3 config.yaml：结构、默认值与兜底

配置由 `server/internal/config/config.go` 定义。三个关键函数：

- `Default()`：返回一份"开箱可用"的默认配置。**未装态也要能起 server**，所以默认值必须可用。
- `Load(path)`：文件不存在时直接返回 `Default()`（不报错）；存在则 yaml 解码后调 `normalize()`。
- `normalize()`：给 yaml 里漏写的空字段逐项补默认，**漏写一项不至于让 server 起不来**。
- `Save(c, path)`：运行时持久化（同目录 `tmp` + `rename` 原子落盘，`0600`）。整份重写，调用方需自行串行化并发写。

#### config 关键字段表

下表只列对部署/二开影响最大的字段，完整结构见 `config.go`。"默认值"取自 `Default()` 与 `normalize()`。

| YAML 路径 | 类型 | 默认值 | 含义 / 注意 |
|-----------|------|--------|-------------|
| `server.addr` | string | 中心 `:8200` / 节点 `:8300` | 监听地址。`normalize()` 按 `node.mode` 决定空值时取哪个默认端口 |
| `server.mode` | string | `release` | gin 运行模式 |
| `server.shutdown_timeout` | duration | `30s` | 优雅退出超时；安装自重启也用它 |
| `server.read_timeout` / `write_timeout` | duration | `30s` / `0` | HTTP 超时；`write_timeout=0` 不限（长任务/SSE 需要） |
| `database.driver` | string | `mysql` | |
| `database.dsn` | string | 安装时生成 | 见下方 DSN 强制项 |
| `redis.addr` | string | `127.0.0.1:6379` | |
| `redis.db` | int | `0` | |
| `jwt.secret` | string | 安装随机生成 | 会话签名密钥 |
| `jwt.access_ttl` | duration | `168h`(7天) | 普通会话 TTL |
| `jwt.admin_ttl` | duration | `4h` | 超管会话 TTL |
| `jwt.issuer` | string | `geo-server` | |
| `crypto.master_key` | string | 安装随机生成 | AES-256-GCM 主密钥，**装后不可变** |
| `storage.root` | string | `./storage` | 其下 `uploads/logs/tmp/vectors/releases` 子目录 |
| `site.url` / `site.name` | string | `""` / `元序界 GEO` | 站点地址与名称（名称务必随租户白标，勿硬编码品牌） |
| `site.tls_cron_token` | string | 安装随机生成 | `/api/v1/public/tls-pending` 自动签令牌；空=该接口关闭 |
| `site.autocert_enabled` 等 | — | — | 自定义域名 TLS，见自定义域名章节 |
| `site.nginx_reconcile_enabled` | bool | `false` | stock nginx server_name 对账开关；Windows/开发保持 false（no-op） |
| `release.source_dir` | string | `source` | "现编现打"节点发布包的源码目录；不存在则打包功能自动置灰 |
| `release.go_bin` / `target_os` / `target_arch` | string | `go` / `linux` / `amd64` | 节点打包目标 |
| `node.mode` | string | `central` | `central` / `node`；**但节点形态真正由编译期固化，config 翻不动**（见 9.7） |
| `node.license_key` | string | 节点安装时填 | 中心签发的授权密钥 |

#### 安装时写入的 DSN 强制项（务必理解，否则中文会写挂）

`writeConfig`（`service.go`）拼 DSN 时强制带几个参数：

```go
out.Database.DSN = fmt.Sprintf(
  "%s:%s@tcp(%s:%d)/%s?charset=utf8mb4&collation=utf8mb4_unicode_ci&parseTime=True&loc=Local&multiStatements=true",
  ...)
```

| 参数 | 为什么必须有 |
|------|--------------|
| `charset=utf8mb4&collation=utf8mb4_unicode_ci` | 有些 MySQL server 级默认 latin1/utf8，不显式指 collation 写中文会报 `Error 1366 (Incorrect string value)` |
| `multiStatements=true` | 启动期 `AutoMigrate` 跑后续多语句迁移需要 |
| `parseTime=True&loc=Local` | 时间字段正确解析为本地时区 |

### 9.4 安装向导：步骤与后端流程

安装向导后端在 `server/internal/domain/install/`，路由由 `handler.go` 的 `Register` 挂在 `/api/v1/install` 下：

| 方法 + 路径 | 作用 |
|-------------|------|
| `GET  /api/v1/install/status` | 安装状态概览（含 `IsNode`、可写性自检、config/lock 绝对路径） |
| `POST /api/v1/install/db/test` | 测 MySQL 连接，返回版本号与兼容性结论（best/good/warning） |
| `POST /api/v1/install/redis/test` | 测 Redis 连接，返回版本号 |
| `POST /api/v1/install/run` | 执行完整安装 |
| `POST /api/v1/install/convert/probe` | 探测目标库能否"升级为独立中心"（只读） |
| `POST /api/v1/install/convert/run` | 执行"节点→中心"升级 |

`Service.Run()`（`service.go`）的核心步骤，**任一子步骤失败就返回错误、不写 lock，保证可重跑**：

```
(0) 已装拦截:s.Installed() → "already installed"
(1) 连 DB + 探测版本               → steps: database connected
(2) 连 Redis                       → steps: redis ok
(3) 独立短连接跑迁移 RunMigrationsRaw → steps: migrations applied
(4) 随机生成三机密(见 9.5)
(5) 单事务:建 super_admin + 标记 setup_state.installed=1
(6) writeConfig 原子写 config.yaml   → steps: config.yaml written
(7) writeLock 写 install.lock        → steps: install.lock written
(8) resp.OK=true,设置自重启提示
```

几个关键设计点：

- **第 (3) 步用 `db.RunMigrationsRaw(*sql.DB 独立短连接)` 而非 `AutoMigrate(gorm)`**，避免影响主连接的事务状态；两者跑的是同一份 `//go:embed` 迁移集（`infra/db/migrate.go`，已装态启动时由 `AutoMigrate` 跑 pending）。
- **第 (5) 步"建超管 + 标记 setup_state"必须单事务**（`createSuperAdminAndMark`）。否则建号成功、标记失败时，重跑安装会因 `username` 唯一冲突卡死，且无法自愈。超管以 `tenant_id=0`、`role='super_admin'` 写入 `users`。
- 密码用 `bcrypt`（cost 12）。

### 9.5 安装时随机生成的三个机密

`Run()` 第 (4) 步一律**随机生成、绝不让用户输入**，生成后写进 config.yaml：

| 机密 | 生成方式 | 用途 | 泄露后果 |
|------|----------|------|----------|
| `jwt.secret` | `genHex(48)`（48 字节 hex） | 会话 token 签名 | 可伪造任意 token |
| `crypto.master_key` | `crypto.GenerateMasterKey()`（AES-256-GCM） | 加密 provider api_key、平台账号 cookie 等敏感字段 | **装后绝不可变**，改了既有密文全部解不开 |
| `site.tls_cron_token` | `genHex(24)` | `/api/v1/public/tls-pending` 自动签 cron 访问令牌 | 随机生成 → 自动签开箱即用，免手填 |

> 二开提示：若要新增自有机密/密钥，仿照这三者在 `Run()` 里随机生成、经 `writeConfig` 落到 config，**绝不让用户在向导里输入**；所有加密字段统一走 `crypto.Cipher(masterKey)`。

### 9.6 安装收尾与 self-restart（双模式自重启）

handler 的 `run` 收尾顺序很关键——**先把 HTTP 响应写完，再异步触发自重启**：

```go
c.JSON(http.StatusOK, resp)   // 1. 先回响应
if resp.OK {
	h.Svc.TriggerComplete()   // 2. 再 go svc.OnComplete()
}
```

`TriggerComplete()` 用 `go svc.OnComplete()` **异步**触发。`onComplete`（定义在 `main.go` 的 `runInstallMode`）会先 `ia.Shutdown(ctx)` 停掉安装服务，再 `selfRestart(log)`。

> 死锁坑（`install_app.go` 注释明示）：`onComplete` 里的 `Shutdown` 会同步等待所有 in-flight 请求结束。如果它在 handler 同步调用，而 handler 自己就是那个 in-flight 请求 → 自己等自己 → 死锁。所以必须异步（`go`）触发。

`selfRestart()`（`main.go`）按平台分两条路：

| 平台 | 做法 | PID | 注意 |
|------|------|-----|------|
| Linux/macOS | `syscall.Exec` 原地替换进程映像 | **不变** | systemd/pm2 不会误判停服，无缝换映像 |
| Windows | `exec.Command` 起子进程 + `os.Exit(0)` | **变化** | 需配合 `start.sh` 重新写 `.pid` 文件，否则进程管理脚本找不到新 PID |

自重启后，新进程再次 `isInstalled()` → 命中 `install.lock` → 走 `runFullMode`，加载刚写好的 config 完成正式启动。

### 9.7 节点形态：编译期固化，config 翻不动

节点（代理独立部署）形态由**打包时的 `-ldflags -X` 固化**，不是 config 能改的（`node/client.go`）：

```go
var compiledMode = "central"                       // 打包节点时 -X ...=node
var compiledCentralAPI = "https://www.yxjai.cn"    // 中心地址,编译期写死
func IsNode() bool { return compiledMode == "node" }
```

节点形态与中心形态的差异：

| 维度 | 中心 | 节点 |
|------|------|------|
| 默认端口 | `:8200` | `:8300`（`main.go` 未装态、`writeConfig` 都会按 `IsNode()` 落 8300） |
| 安装向导 | 不要 license | **必须填 LicenseKey** |
| `/agent` 控制台 SPA | 挂载 | **不挂**（`mountSPAs(... isNode)`，节点用 node 版 admin-web 管本地客户） |
| 中心地址 | 不适用 | `compiledCentralAPI` 编译期固化，**代理不能在 config 改** |
| embedder 模型 | 本地 | 从中心 `/api/v1/node/embedder/model` 拉 |

> 关键不变量：`config.Node.Mode` 翻不动 `IsNode()`。`IsNode()` 只认编译期的 `compiledMode`。安装向导据 `IsNode()` 决定是否要 license、是否落 8300，`writeConfig` 也据它写 `node.mode=node` + `license_key`。

#### 节点→中心升级（convert）

`RunConvert`（`service.go`）把既有节点库**就地升级为独立中心**，与全新安装的关键差异：

- 不建超管、不写 `setup_state`（复用既有库）；
- `master_key` **必须沿用原节点的值**，且用试解密硬校验（`convert.ValidateMasterKey`）——错误密钥绝不放行，否则既有加密数据不可恢复；
- 企业归属归零（`parent_agent_id` 归直属）、清迁出标记、删本机解不开的系统模板；
- **必须用中心版二进制执行**（节点版二进制会被 `if node.IsNode()` 拒绝）；本机已装则提示改用 `geoctl convert-from-node`。

### 9.8 三套 SPA 的嵌入与 history fallback

前端三套 SPA（admin/portal/agent）由 `main.go` 用 `//go:embed` 嵌入，再注入 app 包：

```go
//go:embed admin-web/dist
var adminFS embed.FS
// ...
app.SetAdminFS(adminFS) // app 包不直接 go:embed,避免对目录布局强耦合(embed.go 持有 var)
```

挂载逻辑在 `spa.go` 的 `mountSPA`：

- `/admin/*`、`/portal/*`、`/agent/*` 各自 `fs.Sub` 后挂载；根路径 `/` 跳转 `/portal/`。
- 命中文件 → `writeAsset`：**带 hash 的 vite 产物** `Cache-Control: immutable, max-age=1年`；`index.html` 用 `no-store`（升级后立刻拿新版）。
- 路径目录穿越（`../`）→ `403`。

> 铁律（`spa.go` 注释强调）：**已知 asset 扩展名（`.js/.css/.png/...`）不存在必须返回 404，绝不能 fallback 到 `index.html`**。否则浏览器 dynamic import 一个已不存在的 chunk 时拿到 HTML，解析失败 → `router.onError` 触发 reload → 又拿同一个不存在的 chunk → 死循环。无扩展名/`.html` 的路径才 fallback 到 `index.html`（SPA history 路由）。

未装态由 `install_app.go` 的 `mountSPAs(r, node.IsNode() || cfg.Node.Mode=="node")` 挂同一套；安装期还额外挂了 `corsForInstallMode` 中间件，允许 vite dev server 跨域调安装 API。

### 9.9 二开提示 / 扩展点

| 想做的事 | 怎么改（安全姿势） |
|----------|--------------------|
| 新增安装向导步骤 | 在 `install/dto.go` 加请求字段 → 在 `service.go` `Run()` 流程中插步骤（保证失败 `return error` 且不写 lock，可重跑）；handler 透传 `RunReq` 无需改 |
| 新增 config 配置项 | `config.go` 加 struct 字段 + yaml tag → `Default()` 给默认 → `normalize()` 补空兜底（漏写不致起不来）；需运行时持久化走 `Save()`（调用方串行化） |
| 新增第四套 SPA | `main.go` 加 `//go:embed` + `Set*FS` → `embed.go` 加 var/Setter/Getter → `spa.go` `mountSPAs` 里 `fs.Sub` + `mountSPA`；节点不需要则放进 `if !isNode` 分支 |
| 加业务路由 | 在 `app.go` `New()` 装配 service 后、`Run()` 注册路由处接入；**DB 字段变更必须配 golang-migrate 迁移文件**（`//go:embed migrations`），不要用 gorm AutoMigrate 建表 |
| 新增机密/密钥 | 仿三机密在 `service.go` `Run()` 随机生成并经 `writeConfig` 落 config，绝不让用户输入；加密统一走 `crypto.Cipher(masterKey)` |

最后两条容易踩的坑，单独强调：

1. `master_key` 安装后**绝不可变**，一旦更换，所有用它加密的字段（provider key、平台 cookie 等）全部解不开。备份 config.yaml 时务必妥善保管。
2. `release/source` 目录是**产物快照、不是构建源**（详见 MEMORY 的 `release-source` 笔记）。改 Go 代码不要手动双写 `source/`，由 deploy 流程重新生成；迁移号必须严格大于现有最高号（golang-migrate 会跳过更低号）。

---

## 10. 前端架构（三套 SPA）

GEO 系统的前端不是一个大单体，而是**三个相互独立、技术栈完全一致的 Vue3 单页应用（SPA）**。它们被 Go 后端用 `//go:embed` 编进同一个二进制，由不同 URL 前缀对外提供，再用 cookie 区分会话。本章对比三者定位与差异，并讲清 api 封装、路由、状态、与后端 embed 的关系，以及 admin-web 独有的「中心 / 节点」裁剪。

### 10.1 三套 SPA 的定位与差异

| 维度 | portal-web | agent-web | admin-web |
|---|---|---|---|
| 面向角色 | 企业客户（终端租户） | 代理（中心专属代理端） | 超管 + 独立节点(node)后台 |
| URL 前缀 | `/portal/` | `/agent/` | `/admin/` |
| dev 端口 | 5174 | 5175 | 5173 |
| view 数量 | 57 个 `.vue` | 16 个 | 27 个 |
| 菜单数据源 | 内联在 `MainLayout.vue` | `src/config/menu.ts` | `src/config/menu.ts` |
| 是否分中心/节点形态 | 否 | 否（中心专属） | **是**（同一份代码两种形态） |
| 节点上是否存在 | 是 | **否**（节点不挂 `/agent`） | 是（以 node 形态运行） |

三者共享同一套技术栈与工程约定：

- **技术栈**：Vue 3.4 + Vite 5 + ant-design-vue 4 + Pinia 2 + vue-router 4 + UnoCSS + axios。
- **目录约定（完全一致）**：`src/{api, stores, router, layouts, views, components}`。
- **鉴权方式（完全一致）**：纯 cookie，axios `withCredentials:true`，**无 `Authorization` header、无 localStorage token**。后端按 `/admin`、`/portal`、`/agent` 三个子路径各自签发独立会话 cookie，三套互不串号。

可以把这三套理解为「**同一个模板的三个实例**」：基础设施（axios 客户端、错误兜底、路由守卫范式、白标 store）几乎逐字相同，真正的差异集中在**路由表 / 菜单数据源**，以及 admin-web 的**中心/节点裁剪**。

### 10.2 与后端 embed 的关系（go:embed → spa.go）

前端产物（`dist/`）不是单独部署的静态文件，而是被编译进 Go 二进制。链路如下：

```
main.go  //go:embed admin-web/dist + portal-web/dist + agent-web/dist
        │  把三套 dist 编进二进制
        ▼
app.SetAdminFS / SetPortalFS / SetAgentFS   注入到 embed.go 持有的全局 FS
        │  (embed.go 解耦目录布局,app 包只认 FS)
        ▼
spa.go  mountSPAs(r, isNode)
        │  fs.Sub(AdminFS(), "admin-web/dist") → 挂到 /admin
        │  fs.Sub(PortalFS(), "portal-web/dist") → 挂到 /portal
        │  isNode==false 时才挂 /agent
        ▼
GET /  → 302 重定向到 /portal/
```

关键事实（均见 `server/internal/app/spa.go`）：

- **节点不挂 agent-web**：`mountSPAs` 里 `if !isNode { 挂 /agent }`。节点上没有代理体系，`/agent` 无意义，连前端都不下发，配合后端 `/api/v1/agent/*` 在节点 404，收紧攻击面。
- **history fallback 的精确边界**（这是一个核心坑）：
  - 路径命中已知 asset 扩展名（`.js/.css/.png/.woff/.map/...`，见 `assetExtSet`）且文件不存在 → **必须返回 404**。
  - 无扩展名 / `.html` 的路径（如 `/portal/articles/123`）找不到文件 → 返回 `index.html`，交前端 router 接管。
  - 原因：若给不存在的 `.js` 也 fallback `index.html`，浏览器 dynamic import 会拿到一段 HTML，解析失败触发 `router.onError` → reload → 又请求同一个不存在的 chunk → **死循环**。
- **缓存策略**：`index.html` 用 `no-store`（每次拉最新，保证升级即时生效）；带 hash 的 vite 产物用 `public, max-age=31536000, immutable`（1 年强缓存，hash 变即自然刷新）。

> 二开提示：改任何前端代码后，因为 dist 被 `go:embed` 编进二进制，**必须重新 `vite build` 产物 + 重新编译 Go 二进制**才生效；节点端还要走 release 打包链路（release/source 是产物而非构建源）。

### 10.3 API 层封装（统一 axios 客户端 + cookie 鉴权）

三套各有一份 `src/api/client.ts`，几乎同构（见 `portal-web/src/api/client.ts`）：

```ts
const http = axios.create({
  baseURL: '',          // 各 api 模块自己写全 /api/v1/...
  timeout: 30000,
  withCredentials: true, // cookie 随请求走,鉴权全靠它
})
```

**响应拦截器统一处理**（这是三套唯一的错误出口）：

| 场景 | 处理 |
|---|---|
| 业务错误码 | `FRIENDLY_BY_CODE` 把后端稳定 `code` 译成中文 toast（如 `cert_unverified` → "企业认证尚未通过…"） |
| 401（非登录请求） | 派发 `window` 事件 `geo:unauthorized`，由 layout 监听跳登录 |
| 401（登录请求） | 直接弹友好错误（`bad_credential` 等） |
| 403 / 网络错 / 通用错 | 非静默时 toast |
| 静默白名单 | `install/status`、`*/me`、带 `X-Silent` header 的请求不弹 toast，交调用方自处理 |
| `dim_mismatch` | 知识库向量维度异常，拦截器放行让调用方弹"立即重建"引导 |

差异极小：**portal 的 `FRIENDLY_BY_CODE` 最全**（含 cert / storefront / 数据库约束码如 `data_too_long`），admin 最简。

**API 模块范式**（见 `portal-web/src/api/auth.ts`）：每个 `.vue` 通过 `import http from './client'`，调用一个导出的 `xxxApi` 对象：

```ts
import http from './client'
export const authApi = {
  login: (body) => http.post('/api/v1/public/portal/login', body),
  me:    () => http.get('/api/v1/portal/me'),
  logout:() => http.post('/api/v1/public/portal/logout'),
}
```

其中 `TenantInfo` 携带 **feature flag**（`storefront_enabled / metric_enabled / selfmedia_enabled / cert_status / days_left` 等），这些开关驱动前端菜单显隐与门禁（见 10.6）。

> 二开提示：新增接口务必走 `xxxApi` 对象 + `import http from './client'`，路径写全 `/api/v1/portal/...`（`baseURL` 是空串）。不要绕过 client.ts 直接 `axios.get`，否则丢掉 cookie、超时和统一错误处理。

### 10.4 路由：全同步 import + 单 bundle

三套的 `src/router/index.ts` 都**刻意不使用 lazy / dynamic import**，路由组件全部在文件顶部同步 `import`：

```ts
// 注释明确说明:lazy import 会被 vite 拆 chunk,
// 升级后旧 index.html 引用旧 hash chunk → 404 → reload 死循环
import ArticlesView from '@/views/ArticlesView.vue'
```

配合 `vite.config.ts` 的 `manualChunks:undefined` + `inlineDynamicImports`，整个 SPA 打成**一个 `index.js`**：要么整体加载成功，要么整体失败，不存在「主 bundle 是新版、某个 chunk 是旧版」的中间态。代价是 `index.js` 偏大（约 1.7MB），但面向企业内网可忽略。

**路由守卫链路**（portal / admin，见 `portal-web/src/router/index.ts`、`admin-web/src/router/index.ts`）：

```
beforeEach
 ├─ getInstalled()    // 调 install/status,带 5s 超时 + 模块级缓存,失败回落 installed=true
 │    portal 未装 → /not-installed ; admin 未装 → /install 安装向导
 ├─ meta.public ?     // 公开页直接放行
 ├─ auth.fetchMe()    // 拉会话,失败跳 login(带 redirect)
 └─ [admin 专属] srv.load() → isNode 形态裁剪(见 10.5)
afterEach
 └─ 用 branding 品牌名设 document.title
```

注意：**agent-web 没有安装守卫**（代理端只在已装好的中心上运行）。admin 的标题取自 `menu.ts` 单一数据源（`applyDocTitle` 按路由 name 找 menu label）。

> 二开提示：新增 view 时**绝不能用 `() => import(...)` 懒加载**，必须顶部同步 import 后挂到 `MainLayout` 的 `children`。这是三套共同的硬约束。

### 10.5 中心 / 节点形态裁剪（admin-web 专属）

admin-web 一份代码部署两种形态：**中心超管** vs **独立节点(node)**。区分依据是 `install/status` 返回的 `is_node`。

裁剪在三个层面联动：

1. **状态层**（`admin-web/src/stores/server.ts`）：`useServerStore` 调 `installApi.status()` 拿 `is_node`；导出两份 key 列表：
   - `CENTRAL_ONLY_KEYS = ['payment-config','pricing','node-deploy','agents','audit','providers','metric-rules','wechat-mp']`（中心专属）
   - `NODE_ONLY_KEYS = ['node-account','node-pricing','migration-import','system-update']`（节点专属）
   - 读取失败时按中心处理（更安全，不会误隐藏功能）。

2. **菜单层**（`admin-web/src/config/menu.ts`）：`MenuItem` 带 `centralOnly / nodeOnly` 标记，`visibleGroups/visibleLeaves` 按 `isNode` 过滤侧栏、⌘K 搜索、面包屑、标题（全部派生于这一份 `MENU_GROUPS`）。

3. **路由拦截层**（`admin-web/src/router/index.ts` 的 `beforeEach`）：`srv.load()` 后，若 `isNode` 命中 `CENTRAL_ONLY_KEYS`、或非节点命中 `NODE_ONLY_KEYS`，一律重定向回 `dashboard`——**拦住直达 URL 旁路**。

4. **后端硬门禁**（`spa.go` + handler）：节点不挂 `/agent` SPA，`/api/v1/agent/*` 在节点 404。这是真正的权威边界。

> 关键坑（双处维护一致性）：`menu.ts` 的 `centralOnly/nodeOnly` 标记与 `server.ts` 的 `CENTRAL_ONLY_KEYS/NODE_ONLY_KEYS` 列表**必须严格一致**。漏改一处会出现「菜单隐藏了但 URL 可直达」或反之的不一致。`is_node` 是编译期固化的（节点二进制单独打包），前端只是靠 `install/status` 感知，不是运行期可切换。

### 10.6 feature-flag 驱动的菜单与门禁

portal 的 `tenant` 对象（`portal-web/src/api/auth.ts` 的 `TenantInfo`）携带一组开关，由后端 `/portal/me` 下发，驱动菜单与页面：

- `MainLayout.vue` 的 `computed menuItems` 按开关动态拼接菜单组——例如 `05 立门面` 整组仅当 `storefront_enabled===1` 才出现，自媒体相关项仅 `selfmedia_enabled` 时出现。
- 页面内还有空态 / 门禁兜底（如未认证企业的 cert 引导）。
- 后端再有 `StorefrontGate` / cert 守卫 / `IsNode` 门禁。

**三层防护**（菜单隐藏 → 页面空态 → 后端 Gate），但**权威永远在后端**：菜单/页面门禁只是 UX 层，用户隐藏菜单后仍可直达 URL，必须靠后端 Gate 兜底 403。agent-web 的 `deploy`（独立部署）菜单同理，靠 `requiresNodeDeploy` + 超管为该代理开启的 `node_deploy_enabled` 控制（见 `agent-web/src/config/menu.ts` 的 `visibleMenu`）。

### 10.7 菜单数据源：单一数据源 vs 内联（重要差异）

这是三套之间最容易踩的不一致点：

| | 菜单写在哪 | 派生内容 |
|---|---|---|
| admin-web | `src/config/menu.ts`（`MENU_GROUPS` 6 组，单一数据源） | 侧栏 / ⌘K 搜索 / 面包屑 / 标题全自动派生 |
| agent-web | `src/config/menu.ts`（`AGENT_MENU` 扁平 14 项） | 同上 |
| **portal-web** | **内联在 `MainLayout.vue` 的 `computed menuItems`** | 需手动维护拼接逻辑 + `parentMap` 高亮映射两处 |

portal 是唯一**没有抽出菜单数据源**的：6 大分组（01 建档案 / 02 备语料 / 03 做背书 / 04 铺矩阵 / 05 立门面 / 06 测效果）直接写在 layout 的 computed 里，按 feature flag 动态增删，栏目名走 `branding.navName` 白标。

### 10.8 全站白标（branding store）

三套各有 `src/stores/branding.ts`，**与登录无关**，按访问域名 `window.location.host` 解析品牌：名称、logo、主题色、ICP 备案。企业控制台栏目名与描述（portalNav）由平台 `systemsettings` 统一下发，对直属及代理下属企业强制一致。

- 主题色通过 `applyThemeVar` 注入 CSS 变量 `--g-primary`。
- `document.title` 后缀用品牌名。
- **铁律**：解析失败必须回落 `NEUTRAL_FALLBACK_NAME` 中性词，**严禁回落平台真名**（如「元序界 GEO」）。平台真名只由后端 systemsettings 运行期下发。

### 10.9 全局错误兜底（main.ts）

三套 `src/main.ts` 几乎逐字相同（`createApp + Pinia + router + Antd`），并自带一套全局错误兜底，监听 `window` 的 `error` / `unhandledrejection`：

| 错误类型 | 处理 |
|---|---|
| chunk 加载失败（`isChunkLoadErr`） | `safeReload`，**5s 限流**防 reload 死循环 |
| 良性浏览器噪音（ResizeObserver loop 等，`isBenignBrowserNoise`） | 直接吞掉 |
| 已被拦截器处理的 HTTP 业务错误（`isHandledHttpError`） | 不升级为白屏 |
| 其余渲染致命错误 | `renderFatal` 致命错误页（带清缓存刷新 / 回登录按钮） |

> 二开提示：改全局错误处理或 axios 拦截器逻辑时，记得**三处同步**（`main.ts` × 3、`client.ts` × 3）。它们是独立维护的近似副本，漏改会造成行为漂移（如 portal 拦截器有 cert/storefront 友好码而 admin 没有）。

### 10.10 二开扩展点：新增一个页面

**portal-web（菜单内联，步骤最多）**：
1. 在 `src/views/`（或子目录如 `metric/`）建 `XxxView.vue`；
2. `src/router/index.ts` 顶部**同步 import**，并在 `MainLayout` 的 `children` 加 `{ path, name, component, meta:{title} }`；
3. `src/api/` 建 `xxx.ts`（`import http from './client'` 导出 `xxxApi`，路径写全 `/api/v1/portal/...`）；
4. 在 `MainLayout.vue` 的 `computed menuItems` 对应分组加 `{ key:'/xxx', label, route:'/xxx' }`，并补 `parentMap` 高亮映射。

**admin-web / agent-web（菜单单一数据源，更省）**：
1. 建 view；2. router 同步 import + children（`name` 即菜单 key）；3. api 加模块；4. 在 `src/config/menu.ts` 对应分组 `items` 加 `{ key, label, icon: markRaw(XxxOutlined) }`，**key 必须等于路由 name**——侧栏/⌘K/面包屑/标题自动派生，无需改 layout。

**若新页面区分中心/节点（仅 admin）**：给 menu 项加 `centralOnly:true` 或 `nodeOnly:true`，**同步**更新 `stores/server.ts` 的 `CENTRAL_ONLY_KEYS/NODE_ONLY_KEYS`（两处必须一致），后端按需配 `IsNode` 门禁。

**若新页面受 tenant 开关控制（portal）**：在 `api/auth.ts` 的 `TenantInfo` 加字段，后端 `/portal/me` 下发，`MainLayout` 用 `authStore.tenant?.xxx_enabled===1` 条件拼菜单，页面 `onMounted` 做空态兜底，并由后端 Gate 兜底 403。

### 10.11 易踩坑清单

- **绝不用 lazy/dynamic import 路由组件**：会被 vite 拆 chunk，升级后旧 `index.html` 引用旧 hash chunk 404 → reload 死循环。三套强制同步 import + 单 bundle。
- **spa.go 对 asset 扩展名不存在必须 404**，绝不能 fallback `index.html`（否则 dynamic import 拿到 HTML 死循环）；只有无扩展名/`.html` 的 history 路由才 fallback。
- **admin 节点裁剪是双处维护**：`menu.ts` 标记与 `server.ts` 的 KEY 列表必须严格一致。
- **portal 菜单是内联的**（非 config 单一数据源），改菜单要同时维护 `menuItems` 拼接与 `parentMap` 两处。
- **菜单/页面门禁只是 UX 层，绝非安全边界**：前端三层门禁，权威在后端 Gate。
- **品牌名严禁硬编码平台真名**：解析失败回落中性词，平台真名由后端运行期下发。
- **agent-web 是中心专属**：节点上不挂 `/agent` SPA 且 `/api/v1/agent/*` 404，不存在节点形态。
- **三套 main.ts / client.ts 高度重复但各自独立**：改全局逻辑要三处同步。

---

All facts confirmed against code. Writing the chapter now.

## 11. 内容生成子系统（LLM / 文章 / 图片 / 知识库）

本章面向首次接触本项目、要据此二次开发的研发团队，系统讲解白标 GEO SaaS 的"内容生产中枢"。它贯穿 **关键词矩阵 → AI 拓长尾词 → 标题优化 → 文章正文（RAG 增强、分段续写）→ AI 配图（封面/插图）→ 外发行内样式注入** 全链路，所有 LLM 调用统一经 `server/internal/domain/llm/service.go`，并对独立节点做"密钥不下发、serve-time 幂等计费"的代理履约。

### 11.1 子系统全景与目录

整个子系统由 `server/internal/domain/` 下十余个领域包 + 一个渲染工具包构成，职责单一、相互编排：

```
server/internal/
├── domain/
│   ├── llm/             LLM 业务层（provider 选择、流式、节点中心代理、图片标注）
│   ├── generation/      文章生成主管线（分段续写 + 出口净化 + 落库）
│   │   ├── service.go       Stream/Generate 主流程、分段、buildMessages
│   │   ├── headings.go      标题与正文 H1 强一致
│   │   ├── preamble.go      剥客服腔开场白
│   │   ├── summary.go       可选 LLM 摘要（无机械截取兜底）
│   │   ├── contacts.go      关开关时根治联系方式泄漏
│   │   └── worker.go        批量/自动任务非流式编排
│   ├── prompt/          提示词模板（三级可见性 + 正文密文下发 + 节点联邦）
│   ├── aiprompt/        企业上下文与知识库片段拼装
│   ├── titlebrand/      自动任务单篇标题（时间标签 + 可选品牌词）
│   ├── apiprovider/     provider 池（AES-256-GCM 加密 api_key）
│   ├── embedding/       向量化（多级选源 + LRU + 来源签名）
│   ├── knowledge/       知识库 RAG（chromem 租户隔离、切片、检索）
│   ├── keywordgroup/    关键词矩阵 + AI 拓词（ai_expand.go）
│   ├── keywordtarget/   关键词覆盖目标台账
│   ├── imagejob/        生图后台 worker（封面/插图/图库选图）
│   ├── imagegen/        文生图对接多米异步接口
│   └── articlecover/    远程生图 URL 本地化（下载 + 压缩）
└── render/inlinestyle/  外发文章行内样式注入（x/net/html）
```

> 注：本章涉及的所有文件路径、函数名、字段名均与上述代码核对一致；个别未展开细节请以代码为准。

### 11.2 LLM 调用层（`domain/llm`）

所有文本生成、图片标注最终都收口到 `llm.Service`。它解决三件事：**选哪个 provider、怎么稳定地流式输出、节点如何不拿密钥也能用。**

#### provider 选择优先级

核心是 `pickProvider`（`server/internal/domain/llm/service.go:66`）与 `effectivePreferredProvider`（同文件 `:53`）：

| 场景 | 选择函数 | 规则 |
| --- | --- | --- |
| 多模态（`Multimodal=true`） | `SelectMultimodalLLM()` | 必选多模态模型；**无则直接报错，绝不回落纯文本模型**（文本模型看不了图） |
| 指定/企业选定模型 | `SelectByID()` | 显式 `PreferredProviderID` 优先，否则按 `organizations.llm_provider_id` 解析企业选定模型 |
| 兜底 | `SelectActive()` | 上面选中的 provider 被删/禁用时静默回落平台默认池 |

所有 `Select*` 都只在 **平台公共池（`tenant_id=0`）** 按 `priority ASC, id ASC` 选最优。

> 坑：`SelectActive` 的 `tenantID` 入参已被忽略——2026 起 LLM/图片池统一由平台维护（`tenant_id=0`），企业不再自配 provider，入参仅为历史兼容保留。

#### 流式与稳定性

`Stream`（`:309`）在 `infra/llm` 适配器之上做了生产级加固：15s SSE 心跳保活、240s 单流超时、出错时把已产出的 partial 内容降级返回而非整段丢弃。回调按 `delta/finish/error` 三类拆分。

#### 节点中心代理（密钥不下发 + 幂等计费）

独立节点本地没有 provider 池，`SetCentral`（`:82`）注入 `CentralProxy` 后，节点的 LLM 调用经 FedClient 打到中心履约：

- 中心按 `ProviderID` 选 provider、解密 key、执行调用；
- serve-time 按 `(BillAction, BillRefID)` **幂等强扣代理算力**防白嫖；
- SSE payload 回灌节点 writer。

`HasCentral()`（`:138`）供上层在本地 `SelectActive` 失败时判断能否降级走中心。

### 11.3 加密 key 与密文模板下发

两层加密保护平台资产：

1. **api_key 加密**：`apiprovider` 用 `crypto.Cipher`（AES-256-GCM）把密钥存进 `api_key_cipher`，`SelectActive` 时才 `decryptAndReturn`。编辑 provider 时若传空 key，沿用旧密文（避免误清空）。
2. **提示词模板正文密文下发**（迁移 0093）：模板 `ContentEncrypted=1` 时正文是中心 `master_key` 的密文，节点解不开。`buildMessages` 此时**不本地插值**，而是把 `EncTemplate`（base64 密文）+ `TemplateVars`（插值变量）随 LLM 调用透传中心，由中心解密 + `Interpolate` 后前置为 system message。

```go
// llm 请求结构透传密文模板（server/internal/domain/llm/service.go 附近）
EncTemplate  string            // base64 密文模板，节点解不开
TemplateVars map[string]string // 插值变量，中心解密后替换
```

> 坑：密文模板只能经 central 解密。若节点既拉了密文又配了本地 provider 且 `central` 未注入，会把密文当明文喂 LLM 产生乱码——`buildMessages` 已显式检测并报错，降级为"干净失败"而非脏输出。

### 11.4 提示词模板：三级可见性（`domain/prompt`）

`prompt.Service` 实现防复刻的三级可见性体系：

| 层级 | 标志 | 谁能看正文 |
| --- | --- | --- |
| 系统模板 | `tenant_id=0` | 仅超管；可被 `CopyToTenant` 拉成租户副本 |
| 租户私有 | `tenant_id>0` 且无 `SourceSystemID` | 该租户可见可改 |
| 客户副本 | `SourceSystemID>0` + `ContentLocked=1` | 接口屏蔽正文（`maskNodeLocked`），只能用不能看 |

节点经 `ImportSystemTemplates` 联邦 upsert（幂等键 `tenant_id=0 + source_system_id`，保留本地 `enabled` 状态），`ExportSystemTemplates` 只导 `content_locked=0` 的模板。

> 坑：`Update` 的字段白名单**刻意排除** `content_locked` 与 `source_system_id`。改 Update 逻辑时绝不能放开这两个字段，否则企业可自行解锁、读到系统模板正文。`ContentLocked`（视图屏蔽）与 `ContentEncrypted`（路由解密）是两套正交机制，新增可见性/加密能力时沿用此分离设计。

### 11.5 文章生成主管线（`domain/generation`）

`generation.Service` 是整个子系统的核心，对外两个入口：`Stream`（SSE 流式，单篇）与 `Generate`（非流式，批量/自动任务），**两者口径必须完全一致**。

#### 主流程

```
resolveTemplate (ID 优先 / Code 查系统模板)
  → selectLLMProvider
  → buildMessages (模板 Interpolate + RAG + CTA + 面向客户 + 联系方式硬约束 + 主标题硬约束)
  → 循环分段续写 (llm.Stream/Completion)
  → 出口净化 (stripDoneSentinel → stripLLMPreamble → normalizeHeadings → sanitizeContacts → 可选 summarizeArticle)
  → saveArticle (enforceTitleHeading)
  → articles 表 (status=approved)
```

#### 分段续写写满字数 + 按段计费

单次 LLM 受输出上限写不满长文（上限约 3 万字），故循环最多 `maxSeg` 段：

| 机制 | 函数 / 常量 | 作用 |
| --- | --- | --- |
| 单段 token 自适应 | `segmentMaxTokensFor(remainingChars)` (`service.go:175`) | 按"目标剩余字数"给足 max_tokens，短文不浪费 |
| 最大段数 | `MaxSegmentsForWordRange(wordRange)` (`:204`) | 估算所需续写段数，并作为循环硬上限 |
| 续写消息 | `buildContinuationMessages(sys,user,accumulated)` (`:259`) | 回灌已写正文（assistant）+ 续写指令，让模型接着写 |
| 完结控制 | `doneSentinel = "[完]"` (`:239`) | 模型判定写完只回这三个字，调用方据此停止并全局剥除 |

计费按段：段 `i` 用 `ref = BaseBillRefID + i`。返回的 `GenOutcome`（`:281`）区分两个计数：

```go
type GenOutcome struct {
    BaseBillRefID     int64
    BilledSegments    int // 成功产出内容的段数,对 [Base, Base+Billed) 各扣一次客户算力
    AttemptedSegments int // 实际发起段数,对 [Base+Billed, Base+Attempted) 退中心 serve-time 预扣
}
```

> 坑：即使生成失败（`Article==nil`），也必须返回非 nil 的 `GenOutcome`（填好 `AttemptedSegments`），让调用方精准退掉每段中心 serve-time 预扣，否则代理被白扣。`before` 切片用字节口径但 delta 是完整字符串，落在 UTF-8 边界安全。

#### 标题与正文 H1 强制一致（`headings.go`）

产品红线：标题字段与正文主标题（H1）必须一字不差。规则是"标题先定为权威，正文 H1 向标题对齐"：

| 函数 | 行 | 作用 |
| --- | --- | --- |
| `singleLineTitle` | `headings.go:39` | 把标题折叠为单行（标题字段与 H1 用**同一份文本**落库） |
| `enforceTitleHeading` | `:53` | 正文首个 H1 整体按字面替换为 `# <title>`（无则前置插入） |
| `normalizeHeadings` | `:74` | 删空标题、层级整体上提，跳过代码围栏 |

```go
// headings.go:31 —— 锚定正文最开头的单个 H1,行尾边界防截半
var leadingH1Re = regexp.MustCompile(`\A\s*#[ \t]+[^\r\n]*`)
// :63 —— 必须用 ReplaceAllLiteralString,标题可能含 $（如「$100优惠」）
return leadingH1Re.ReplaceAllLiteralString(content, heading)
```

> 坑：(1) 标题字段与 H1 必须用同一份 `singleLineTitle` 文本，否则标题内部换行会被 `leadingH1Re` 的行尾边界把 H1 截半、与字段分叉且非幂等。(2) 替换必须用 `ReplaceAllLiteralString`——`ReplaceAllString` 会把标题里的 `$1`/`$名` 当分组展开破坏标题。prompt 侧另加【主标题硬约束】让流式预览即刻正确。

#### 确定性出口净化

生成后、落库前依次跑一串纯函数（`Stream` 与 `Generate` 必须同口径）：

| 出口 | 文件 | 行为 |
| --- | --- | --- |
| `stripDoneSentinel` | service.go | 全局移除 `[完]` 控制 token |
| `stripLLMPreamble` | preamble.go | 只扫前 4 非空行，剥"好的，作为…为您撰写…"客服腔开场白 |
| `normalizeHeadings` | headings.go | 规整标题层级 |
| `sanitizeContacts` | contacts.go | 关联系方式开关时确定性过滤手机号/URL/整行 |
| `summarizeArticle` | summary.go | 可选第二次 LLM 摘要 |

> 坑：**摘要绝不机械截取兜底。** 不勾开关 / LLM 失败 / 清洗削空，一律落空。把正文前 N 字当摘要外发是产品红线（媒体预览会出现重复假摘要）。出口顺序固定，`OnFinish` 在分段续写中被 `finishSuppressingCB` 吞掉中间段，末尾统一补发一次防前端状态闪烁。

### 11.6 知识库 RAG（`domain/knowledge`，chromem）

每个租户一个独立 chromem collection，**物理隔离 + metadata.tenant_id 二次校验**，强制 `tenant_id` 过滤。

**写入** `embedAndPersist`（`service.go:325`）：段落感知切片（`MaxChars 1000 / Overlap 200`）→ 加 title 前缀提召回 → 一次 batch embed → chromem `AddChunks` → SQL `knowledge_chunks`。

**检索** `SearchWithOptions`（`:899`），`SearchOptions`（`:861`）关键字段：

| 字段 | 含义 | 文章生成取值 |
| --- | --- | --- |
| `MinScore` | 相似度阈值 | 0.20（AI 客服 0.30，Portal 0） |
| `DedupByItem` / `MaxPerItem` | 同 item 去重 | 视场景 |
| `CandidateMultiplier` | 取 `TopK*N` 候选再过滤/重排 | 一般 3 |
| `ItemIDs` | 手动选库（只检索指定 items） | 空=全库 |
| Reranker | `SetReranker` 注入式二次重排 | 可选 |

> 坑：**chromem 无 `$in` 集合操作。** 手动选库（`ItemIDs` 非空）时，必须把候选数抬到全库 chunk 总量再后置过滤（见 `:923`），否则选中 item 里全局排名靠后的 chunk 进不了候选池，导致漏召回、甚至静默降级为"无知识库生成"。

### 11.7 embedding 多级选源（`domain/embedding`）

向量化按优先级选源，并把来源绑进签名防失真：

```
租户 apiprovider  >  内置 ONNX backend  >  hash 兜底(GEO_ALLOW_LOCAL_EMBED)  >  ErrNoProvider
```

带 LRU 缓存（key = provider + model + text）。`Signature` 把向量绑定到"来源|模型"，`assertVectorDim` 检测维度切换。

> 坑：换 embedding 源会导致维度/余弦失真。换源后旧向量的签名不匹配，应跳过或重建向量库，否则新老向量做余弦相似度毫无意义。

### 11.8 关键词矩阵与 AI 拓词（`domain/keywordgroup`）

`keyword_groups.expand_mode`（迁移 0096/0105）三模式（`service.go:47`）：

| 模式 | 数据源 | 说明 |
| --- | --- | --- |
| `ai`（默认） | `ai_keywords` 缓存 | 建/改配置/手动 refresh 时后台异步调 LLM 落缓存；`Expand` 热路径零成本读 |
| `mechanical` | `combine_modes` | 确定性笛卡尔组合（多组维度并集） |
| `manual` | `manual_keywords` | 手动清单 |

AI 拓词逻辑在 `ai_expand.go`：`buildAIExpandPrompt` 严格用矩阵 5 维词组合、跨条轮换、去语义重复、**零行业硬编码**；`parseAIKeywords` + `salvageKeywords` 能从截断 JSON 里抢救；`Expand` 空回落机械永不空。

> 单篇生成只传 **1 个** `focusKeyword`（防开头堆词）。`keyword_targets` 表用 `target_count/published_count + IncrPublished` 累计覆盖目标。

### 11.9 图片生成（`imagejob` / `imagegen` / `articlecover`）

封面与插图由后台 worker 产出，两条路：**AI 生图** 与 **图库选图**。

`imagejob.Service.Submit`（`service.go:209`）：预检算力（`CheckCreditEnough`）→ 扣费（`ChargeCreditConsume`）→ `go run` 异步。worker `run` 流程（12min deadline）：

```
LoadOrgContext + 知识库片段
  → enhanceArticleCoverPrompt(16:9 无文字) / enhanceGalleryPrompt(五要素)
  → absolutizeImageRefs 注入企业 Logo 参考图(正文插图不注入 Logo)
  → imagegen.Generate(多米 async=true submit + 轮询 600s)
  → articlecover.LocalizeRemoteImage(下载 32MB/90s + 压缩落 uploads)
  → article.UpdateCover / ReplaceInlinePlaceholder(inline://N)
```

图库模式 `runGallery`（`:573`）跳过 AI/计费，三级选图：

```
PickByEmbedding(语义向量)  >  PickByAnnotation(关键词标注)  >  随机
```

`imagegen.Service` 对接多米 `duomiapi` 异步接口（POST `async=true` + 轮询 `/v1/tasks`），带 refs 失败时丢 Logo 纯文本重试兜底，3 次退避重试。

> 坑：(1) **失败 / 僵尸 / panic 三条路径都必须 `RefundByRef("image_job", id)` 幂等退费**（图库模式从未扣费=no-op；node 形态自动双账本冲销），否则进程重启/异常终止漏退、客户被白扣。`RestartZombies`（`:342`）清僵尸时也走这条。(2) Logo 参考图存相对 `/uploads` 路径，必须 `absolutizeImageRefs` 用 `siteBase`（`cfg.Site.URL`）绝对化，未配则丢弃 Logo（封面无品牌但不硬失败，绝不阻断生成）。

### 11.10 外发行内样式注入（`render/inlinestyle`）

媒体广场/自媒体编辑器普遍带不走 `<style>`/class，只有行内 `style=` 存活。`inlinestyle.Apply` 用 `x/net/html` parser 上下文感知注入样式：

- `DefaultProfile` 灰阶品牌中性（16px / 1.8 行高 / 2em 首行缩进 / 两端对齐）；
- `blockquote/li/td` 内的 `<p>` 不缩进，纯图段落居中；
- 已带非空 `style` 不覆盖（表格列对齐合并例外）；解析失败/整页文档原样返回，不增删标签。

> 坑：样式值禁含 `>` 和字面 `src=`——各 publisher 的 `[^>]*` 图片正则会被截断。**仅 meiti / 百家号 / CSDN 三出口有效**，其余平台物理剥 style；必须在 `uploadAndRewriteImages` 之后 `Apply`，且**绝不写回存储**。

### 11.11 端到端流程串联

```
单篇(SSE):  article handler → generation.Stream → buildMessages(模板+RAG+硬约束)
            → 分段 llm.Stream → 出口净化 → saveArticle → articles(approved)

批量/自动:  worker/automationexec → titlebrand.OptimizeTitle(先定标题+品牌词)
            → generation.Generate(同分段口径) → 落库 → imagejob.Submit(封面/插图)

节点履约:   节点 generation → llm.Service(central!=nil) → CentralProxy 经 FedClient 打中心
            → 中心选 provider + 解密 EncTemplate 插值 + serve-time 幂等扣代理算力 → SSE 回灌

AI 配图:    imagejob.Submit(预检+扣费) → enhance*Prompt(LLM 改写) → imagegen(多米)
            → articlecover.Localize → UpdateCover/ReplaceInlinePlaceholder
            → 成功标 succeeded;失败/僵尸 fail → RefundByRef 幂等退费
```

### 11.12 二次开发提示 / 扩展点

| 需求 | 做法 | 注意 |
| --- | --- | --- |
| 接新 LLM provider | `api_providers` 加记录（`Driver=openai` 兼容即可），无需改代码 | 新 driver（如 anthropic）需扩 `infra/llm` 适配器；多模态置 `multimodal=1` 才能被图片标注/智能选图选中 |
| 接新文生图供应商 | 目前 `imagegen` 硬编码多米协议（`async=true` + `/v1/tasks` 轮询） | 抽象 driver 或加 `provider.extra` 协议分支，保持 `GenerateInput/GenerateResult` 契约 |
| 新增内容清洗出口 | 在 `Stream`/`Generate` 出口段（`stripDoneSentinel` 之后、`saveArticle` 之前）加纯函数 | **两处必须同口径**；务必幂等、宁漏不误删（仿 contacts/preamble/headings/summary） |
| 新增计费动作 | 必配种子价（否则白送，铁律） | 节点路径走 `BillAction+BillRefID` 幂等扣费 + 失败 `RefundByRef`；ref 须生成会话级稳定 id |
| 接新自媒体平台样式 | 平台保留 style 才在 publisher 渲染后调 `inlinestyle.Apply`（图片改写之后） | 样式参数集中改 `DefaultProfile`，不动遍历逻辑 |
| 扩展 RAG | `SetReranker` 注入二次重排；新过滤维度走 `SearchOptions` | chromem 只支持精确 `Where`，集合操作需候选放大 + 后置过滤（见 `ItemIDs`） |
| 新增模板可见性/加密 | 沿用 `ContentLocked`（视图）与 `ContentEncrypted`（路由）分离 | **Update 白名单绝不放开 `content_locked`/`source_system_id`** |

**贯穿性铁律（白标 SaaS 命门）**：任何对外 prompt 必须随租户真实业务（企业资料/知识库/线索）自适应，严禁写死行业、客户类型、示例词；品牌名全程从 `org.Name` 变量化，绝不硬编码"元序界 GEO"之类的具体品牌。

---

## 12. 自媒体浏览器发布器子系统

本章讲解"用真浏览器把文章发到各自媒体平台"的子系统。它是本项目最重型、最容易踩坑的模块之一：用 go-rod 驱动真实 chromium，登录平台、把标题/封面/正文/插图填进各家千奇百怪的富文本编辑器并点发布。本章聚焦两件二开者最需要先吃透的事——`platform.Publisher` 接口契约与 `browserkit` 复用层；"如何从零接入一个新平台"的逐步操作放在后续 Cookbook 章完整展开（本章先给出骨架与扩展点）。

> 关于"为什么不做通用 DSL"：项目早期尝试过用一套 DSL 描述所有平台的发文流程，但 ProseMirror/Draft.js/Quill 这类复杂编辑器啃不动，已下线。现行设计刻意回到"每平台一份手写 Go 代码"。这是一个有意识的取舍，二开时不要试图再造通用引擎。

### 12.1 整体架构：三层

```
┌─────────────────────────────────────────────────────────────┐
│  selfmedia 域 (编排层)                                          │
│  队列/对账循环 · 双层并发限流 · 硬看门狗 · 代理IP分配 ·          │
│  交互式登录 · 去重/每日上限/账号失败转投                          │
│  server/internal/domain/selfmedia/                            │
└───────────────┬─────────────────────────────────────────────┘
                │ 调 platform.Build(code, Deps) 取实例
                ▼
┌─────────────────────────────────────────────────────────────┐
│  platform 包 (契约层)                                          │
│  Publisher 接口 · 8 个统一错误码 · 进程级注册表 ·               │
│  Deps/BrowserProvider/CaptchaSolver · cookie 解析 · 视口工具    │
│  server/internal/domain/platform/                            │
│                                                              │
│  ├─ browserkit/   平台无关 go-rod 原语 + markdown 渲染 + 图片   │
│  └─ captchaocr/   纯 Go 字符验证码 OCR (onnxruntime+ddddocr)    │
└───────────────┬─────────────────────────────────────────────┘
                │ 各平台子包 init() 自注册到注册表
                ▼
┌─────────────────────────────────────────────────────────────┐
│  9 个平台专用子包 (实现层)                                       │
│  baijiahao(样板) toutiao zhihu csdn cnblogs                    │
│  jianshu sohu netease bilibili                                │
│  server/internal/domain/platform/<code>/                     │
└─────────────────────────────────────────────────────────────┘
```

三层职责边界很清晰，二开时请对号入座：

| 层 | 目录 | 你在什么时候改它 |
|---|---|---|
| 契约层 platform | `server/internal/domain/platform/` | 改全平台共有的接口/错误码/复用原语时（影响面大，慎改） |
| 实现层 `<code>` | `server/internal/domain/platform/<code>/` | 接新平台、修某平台的发文 DOM 逻辑时（最常改，影响隔离） |
| 编排层 selfmedia | `server/internal/domain/selfmedia/` | 改队列/限流/代理/去重/登录等跨平台编排策略时 |

底层 chromium 进程的生命周期管理在 `server/internal/infra/browser/`，通过 `adapter.go` 适配成契约层认得的 `BrowserProvider`。

### 12.2 核心契约：`platform.Publisher` 接口

契约定义在 `server/internal/domain/platform/publisher.go`。每个平台必须实现 6 个方法：

| 方法 | 职责 | 备注 |
|---|---|---|
| `Code()` | 返回平台机器码（如 `baijiahao`） | 必须与 `spec.go` 中的 Code 一致 |
| `Name()` | 返回中文名（如 `百家号`） | 用于后台展示 |
| `Login(...)` | 自动登录 | 多数平台无自动登录，直接返回 `ErrUnsupported`；cookie 靠交互式登录或导入 |
| `CheckHealth(...)` | 打开后台首页判断登录态是否还活 | 返回 `HealthReport` |
| `Publish(...)` | 核心：跑完整发文流程 | 返回 `PublishResult` |
| `FetchStats(...)` | 拉阅读量等数据 | 多数平台未实现 |

#### 关键数据类型

- **`Account`**：平台账号，含 `CookieBundle`。
- **`CookieBundle`**：四类存储（cookies / localStorage / sessionStorage 等），由交互式登录或导入填充。
- **`Article`**：要发布的文章。重点字段：
  - `CoverLocalPath` —— 封面的**本地磁盘路径**（不是 URL）；
  - `InlineImages map[原URL]本地路径` —— 正文插图的"原 URL → 本地文件"映射。
  - 这两个字段体现一条铁律：**浏览器 file input 只吃本地文件，不吃 URL**（见 12.4 图片本地化）。
- **`PublishOpts`**：`DryRun`（跑到发布前停，不真发）、`OnStep`（步骤回调，供 viewer/日志）、`SnapshotDir`（截图落盘目录）。
- **`PublishResult`**：发布结果，含公开链接、平台文章 id 等。
- **`HealthReport`**：健康检测结果。

#### 8 个统一错误码（最重要的契约）

所有平台内部的任何错误，最终都必须 `errors.Is` 归类成下面 8 个之一。Service 层完全依赖这套错误码做分流，**归错会直接导致错误的重试/转投/扣费行为**。

| 错误码 | 语义 | Service 层据此做的事 |
|---|---|---|
| `ErrLoginRequired` | 登录态失效（passport 重定向等） | 触发重新登录 |
| `ErrCaptcha` | 遇到验证码且无法自动过 | 转人工 |
| `ErrRateLimit` | 被限频 | 退避后重试 |
| `ErrContentRejected` | 内容被拒/必填缺失/企业额度满 | **不重试**（重发也没用） |
| `ErrAccountBanned` | 账号被封 | 标记账号、可触发转投 |
| `ErrPlatformDown` | 平台不可用 | 退避后重试 |
| `ErrUnsupported` | 该能力不支持（如无自动登录） | —— |
| `ErrUnknown` | 兜底 | —— |

> 二开提示：归类错误码是接平台时最容易出错、后果最严重的一步。判断标准是"这个码代表的状态下，重发/转投是否安全且有意义"。例如"内容已经发出去了但抓链接失败"绝不能归到会触发转投的码，否则会双发。

### 12.3 注册机制：进程级注册表

注册表在 `server/internal/domain/platform/registry.go`。

- 每个平台子包的 `init()` 调 `platform.Register(code, ctor)` 自注册，`ctor` 是 `func(Deps)(Publisher, error)`。
- **但 `init()` 只有在包被导入时才会执行。** `server/internal/domain/selfmedia/platforms_import.go` 用空导入触发全部 9 个子包的 `init()`：

```go
import (
    _ "github.com/yuanxujie/geo-system/internal/domain/platform/baijiahao"
    _ "github.com/yuanxujie/geo-system/internal/domain/platform/toutiao"
    // ... 其余 7 个
)
```

  **不加这一行，平台就处于休眠状态**——注册表里没有它，`Build` 会找不到。这是接新平台最隐蔽的漏接点。

- `Register` 遇重复 code 会 `panic`（故意的，暴露 code 冲突）。
- Service 发布时 `platform.Build(code, Deps{Browser, Captcha})` 取实例。**每条发布任务一个新实例**，所以 `ctor` 必须轻量（别在构造里建浏览器）。

#### `Deps`：注入依赖

`Deps` 结构携带平台运行所需的外部能力：

| 字段 | 类型 | 说明 |
|---|---|---|
| `Browser` | `BrowserProvider` | 提供账号隔离的浏览器页面 |
| `Captcha` | `CaptchaSolver` | 字符验证码识别（可能为 nil，须回落） |

`registry.go` 只 import go-rod 这种叶子库，定义最小接口 `BrowserProvider` / `PageSession` / `CaptchaSolver`，**避免反向依赖**编排层。这是分层能成立的关键。

### 12.4 `browserkit`：平台无关复用层

`browserkit` 是接新平台时最该优先复用的工具箱，位于 `server/internal/domain/platform/browserkit/`。手写平台代码时，凡是"任何平台都要做的事"都应该走这里，而不是各平台各写一遍。

| 文件 | 提供的能力 | 接平台时怎么用 |
|---|---|---|
| `images.go` | `ExtractImageRefs`（含 `/uploads` 相对路径，生产主用）、`ExtractImageURLs`（只 http）、`DownloadImagesV2`（并发下载+UA/Referer 反盗链+重试+webp→jpg）、`StripMarkdownImages`/`MarkdownImagesToHTML`/`ReplaceImagesInContent`/`CleanupImages` | 提取正文图引用、下载外链图、转码 |
| `render.go` | `RenderMarkdownToHTML`（goldmark GFM，与 meiti 同口径，把 `##`→h2、`**`→strong、`![]()`→img）、`StripLeadingTitle` | **正文进富文本编辑器前必先渲染**，杜绝 markdown 字面 |
| `primitives.go` | `ApplyCookies`、`EvalScript`（剥 IIFE）、`WaitVisibleBy`/`HasElementBy`（支持 css/xpath/text/regex）、`SetFilesOnInput`（给隐藏 file input 喂本地文件，走 CDP `DOM.setFileInputFiles`）、`WaitImagePreview`（轮询图床上传完成） | 注入 cookie、等元素、上传图、等上传完成 |
| `resolve.go` | `ResolveLocalPath`（`/uploads` web URL 反解成磁盘绝对路径，内置防目录穿越） | 站内图喂 file input 前反解 |

#### 图片本地化（一条必须理解的链路）

浏览器的 `<input type=file>` 只接受本地磁盘文件。所以发布前，编排层 `Service.localizeArticleImages` 会把 `article.Content`/`CoverURL` 里的所有图统一落盘：

- 站内图（`/uploads` 路径）→ `ResolveLocalPath` 反解为磁盘路径；
- 外链图 → `DownloadImagesV2` 下载到 tmp；
- 结果填进 `Article.CoverLocalPath` 与 `Article.InlineImages`。

publisher 拿到 `Article` 后：把每张本地图通过 `SetFilesOnInput` 喂给平台图床上传控件 → 用 `WaitImagePreview` 轮询上传完成拿到平台 CDN URL → 把正文里的原 URL 原位替换成平台 CDN URL。

> 关键纪律：判断"图传完了没"一律用 `WaitImagePreview` 轮询，**绝不用固定 `sleep`**；图传不上去就把这张 `<img>` 整个删掉，**绝不留外链**（外链多半被平台反盗链拦掉，发出去是裂图）。

#### 平台特有奇技放哪

各家编辑器的怪招（如百家号合成 `ClipboardEvent`、头条靠 SVG path 指纹定位图片按钮）写在各自平台子包里，**不要往 browserkit 塞**。browserkit 只放真正平台无关的东西。

### 12.5 `captchaocr`：纯 Go 字符验证码识别

位于 `server/internal/domain/platform/captchaocr/ocr.go`。

- 用 `onnxruntime_go` + `go:embed` 把 ddddocr 默认模型 `common_old.onnx`（CRNN+CTC）与 `charset.json` 嵌进二进制，逐字节复刻 ddddocr 推理管线。
- 实现 `platform.CaptchaSolver.Recognize`，经 `Deps.Captcha` 注入（启动期 `Service.SetCaptcha`）。
- **只处理字符型图片验证码**（看图填字）。滑块、极验等一律返回 `ErrCaptcha` 转人工——**绝不模拟拖拽滑块，这是产品红线**。
- 目前仅 B 站在用：遇到 `.bili-img-verify` 字符码时，`deps.Captcha==nil` 则回落 `ErrCaptcha` 人工，否则读验证码图 base64 → `Recognize` → 原生 setter 回填 → 点确认，失败换一张重试。

> 编译命门：`captchaocr` 依赖 cgo，**必须 `CGO_ENABLED=1`** 才会编进真正的 OCR；非 cgo 构建走 `ocr_stub.go`，`Recognize` 直接返回 `ErrNotCompiled`、自动回落人工。模型必须用 `common_old.onnx`，`common.onnx` 是 beta 版输出元数据有 bug。

### 12.6 发布编排：队列、对账、看门狗

编排层不另起队列表，**复用 `publish_records` 表**做发布队列（与媒体广场 meiti 共表，靠 `platform_code` 区分）。核心在 `server/internal/domain/selfmedia/service.go` 与 `publish.go`。

#### 主链路

```
Dispatch (校验账号/平台/去重/每日上限 → 建 pending 记录, review_status=auto_approved)
   │
   ▼
loop / reconcileOnce (每 30s, 首次 15s; 取一批 pending, 双层限流内 go runWorker)
   │
   ▼
runWorker (注册 cancel + 看门狗 select)
   │
   ▼
processOne (配图门禁等图齐 → CAS 认领 pending→running → 去重兜底)
   │
   ▼
runPublish (装配 Article + 本地化图片 + 分配代理 → platform.Build → pub.Publish)
   │
   ▼
翻 success + published_url + MarkPublished
```

定期维护任务（每 10 轮）：`recoverStaleRunning`（running > 12min 的僵尸回退 failed）+ `sweepUnpublishedSuccess`（补翻"已发但徽标未发"的文章状态）。

#### worker 卡死硬看门狗（最硬核的一段）

`runWorker` 外层是 `select { <-done | <-time.After(workerHardTimeout = 8min) }`，`processOne` 跑在内层 goroutine。即便底层 CDP/建页无界阻塞、6min 的 `publishTimeout` ctx 都叫不醒它，8min 后看门狗会 `workCancel` + 关页 + `failRecord` 翻 failed，然后**无条件释放两层并发名额**、放弃那个卡死的 goroutine。

时序铁律：

```
publishTimeout(6min) < workerHardTimeout(8min) < staleRunningAfter(12min)
```

名额释放铁律：**恰好释放一次**——只在外层 select 之后无条件释放一次，内层 goroutine 绝不碰 limiter。`select` 二选一保证 release 必然且仅一次。这修复了"`per_tenant=1` 时一个卡死 worker 永久霸占名额，堵死整条队列"。

#### 双层并发限流

在 `server/internal/domain/selfmedia/limiter.go`：

- `concurrentLimiter`：全局并发（默认 16），mutex+counter，运行时可改 max 不丢 token；
- `tenantLimiters`：每租户一个，懒建。**单租户并发默认 1，强烈建议保持 1**（原因见 12.9 坑）。

### 12.7 代理 IP 分配（共享/独享）

按 `organizations.proxy_dedicated` 逐企业切换，登录/发文/健康检测走**同一出口 IP**（风控眼里同一台机器）：

| 模式 | 函数 | 绑定粒度 |
|---|---|---|
| 独享 | `proxy.AssignForTenant` | 整企业一个出口 IP（跨所有平台同 IP，与 AI 测评同口径） |
| 共享（默认） | `proxy.AssignShared(平台码, 真实账号id, cap)` | 按(平台,账号)绑定，同平台最多挂 N 个账号（`proxy_platform_cap` 默认 1），跨平台可复用 |

代理对 9 个 publisher **完全透明**：publisher 一律调 `NewPageForAccount(id, "")` 传空 proxyURL，由 `proxyProvider` 包装链把空串改写成租户分配的代理 URL。所以**接新平台不需要写任何代理代码**。

`require_proxy` 开关决定分配不到代理时是降级直连还是直接失败。

### 12.8 交互式登录会话

去二维码模式，逻辑在 `server/internal/domain/selfmedia/login.go`。

`CreateLoginSession` 起一个 headless 浏览器导航到登录页，经 viewer（CDP screencast）让用户在前端**自助登录**（扫码/账密/收验证码，TTL 15min）。`targetAccountID=0` 新增账号、`>0` 重新登录刷 cookie。轮询到 auth cookie 或用户手动确认后，`collectBundle` 收集 cookies+storage，按 `RequiredCookieNames` 校验齐全才 `saveAccountFromLogin` 落库。

命门：

- **必须先把页面暴露给 viewer，再导航**。`page.Navigate` 默认阻塞等导航完成，重页面在生产 headless 下可能卡满超时；若 Navigate 后才暴露，期间 viewer 拿到 nil 黑屏无限重连。
- 走代理时**跳过 TCP 预检**（测的不是浏览器实际路径）；直连时先 `net.DialTimeout` 预检端口快速判死（防 CDN 黑洞导致导航永久挂起）。
- cookie 轮询、收尾抓取都要加超时盒（黑洞挂起时 `Cookies()`/`Eval()` 可能永不返回）。

### 12.9 平台规则单一数据源：`spec.go`

`server/internal/domain/selfmedia/spec.go` 是 9 平台规则的**单一数据源**。每平台一项，字段：

| 字段 | 用途 |
|---|---|
| `Code` / `Name` | 必须与 publisher 的 `Code()` 一致 |
| `LoginURL` / `HomeURL` | 登录页、后台首页 |
| `AuthCookieNames` | **登录判定** cookie（"登录后才出现"的那种） |
| `RequiredCookieNames` | 落库门槛（必须齐全才认为登录态完整） |
| `TitleMin` / `TitleMax` / `ContentMin` / `CoverRequired` | 发布前合规校验 |
| `Enabled` | 开关（真站校准通过前置 false 不开放） |
| `Note` | 备注 |

`Spec.Validate` 做发布前文章合规校验。

> 坑：`AuthCookieNames` 只能放"登录后才出现"的 cookie。访客态就种下的设备 cookie（如头条 `ttwid`）**绝不能进**，否则用户还没登录就被误判成功，存下残缺登录态，首次发文即报登录失效。

### 12.10 去重 / 每日上限 / 失败转投

| 机制 | 文件 | 要点 |
|---|---|---|
| 内容去重 | `dedup.go` | 企业级 `selfmedia_dedup_mode`（none/all/per_platform，默认 all）；`activeDedupStatuses` **不含 failed**（失败可换平台重投）；`dedupConflict` 查询必须 `platform_code IN AllCodes()` 排除共表的 meiti 记录 |
| 每日上限 | `dailylimit.go` | 账号级，按北京自然日；`countTodayForAccount` 数 pending/running/success |
| 失败转投 | `failover.go` | `shouldFailover` 只对"平台确定未发出"的码（login/banned/captcha/rate_limit）转投；`tryAccountFailover` 复用 `Dispatch` 继承全部守卫，天然终止防双发 |

注意两套幂等正交：去重排除 failed，但 `Dispatch` 的**基础设施硬幂等连 failed 也占位**（防记录暴涨，重发走 `RetryRecord`）。

### 12.11 浏览器底座自愈（`infra/browser`）

`server/internal/infra/browser/browser.go` 的 `Manager`：

- 按 `proxyURL` 复用 chromium 进程、按 `accountID` 用 Incognito 隔离 cookie jar；
- `deriveFingerprint` 稳定指纹反检测（UA/WebGL/canvas/audio 噪声）、`alignChromeVersion` 对齐**真实** chromium 版本（伪造高版本会让版本敏感站编辑器挂）；
- `createTabBounded` 用非毒化的超时盒建 tab；
- `RecreateBrowser` 自愈重建。

`adapter.go` 的 `providerAdapter.NewPageForAccount`：建 tab 撞 `ErrBrowserUnresponsive`（浏览器被毒化）时，`RecreateBrowser` 重建 chromium 重试一次。这修复了"一个平台卡死被强杀 → 共享 chromium 被毒化 → 后续每个发布建 tab 各挂 8min 级联堵队列"。

### 12.12 二开提示与高频坑

接新平台的完整步骤见后续 Cookbook 章；这里先给骨架与必避的坑。

**接新平台骨架（7 步，细节见 Cookbook）：**

1. 探真站：写交互式登录 smoke 拿真 cookie，再写 explore 探针 dump 出标题框/正文编辑器框架/封面控件/`input[type=file]`/发布按钮 selector。一切以真站为准（DOM 会漂移）。
2. 建子包 `server/internal/domain/platform/<code>/`：`const Code`、`init()` 注册、`Publisher` struct（URL 设成可覆盖字段供测试）、实现 6 方法，核心拆成可测的 `Run`。
3. 写发文逻辑：正文必 `RenderMarkdownToHTML`；每张图上传图床换 CDN URL；按编辑器类型灌入（CKEditor=`setData`、Quill=`dangerouslyPasteHTML`、ProseMirror/Draft.js=合成 paste `text/html` 或真键盘、UEditor=`execCommand insertHTML`）；图走 `SetFilesOnInput`+`WaitImagePreview`；发完核验 `##`/`**`/`![` 计数=0 且 h2/strong/img>0。
4. 错误归类到 8 个码。
5. 在 `spec.go` 加规则项（先 `Enabled:false`）。
6. **在 `platforms_import.go` 加空导入**（漏了平台休眠）。
7. 测试三件套：假编辑器集成测试（hermetic CI）、真账号 smoke（env gated，默认 dry-run）、explore 探针。校准过再把 `spec.Enabled` 改 true。

**高频坑清单：**

- **单租户并发必须保持 1**：去重与"同账号同篇"幂等的并发兜底依赖同租户严格串行。调到 ≥2 会让同一篇被多发、破坏去重，除非先给 `publish_records` 加唯一约束。
- **看门狗名额"恰好释放一次"**：只在外层 select 后释放，内层绝不碰 limiter。时序 6min < 8min < 12min 不可乱。
- **建 tab 绝不能用 browser 级 `Timeout()`+`CancelTimeout()` 包 `Page()`**：`Page()` 会在超时 ctx 下 `initEvents`，`CancelTimeout` 级联取消 page 的 sessionCtx 连根杀掉事件系统（已复现）。必须用 goroutine 跑 `Page()`+select 兜超时（`createTabBounded`），超时返 `ErrBrowserUnresponsive` 交适配器自愈。
- **正文绝不把 markdown 字面塞进富文本编辑器**，必先渲染 HTML。**唯一例外是博客园**——它是原生 markdown 编辑器，要保持 markdown 原文直填，转 HTML 反而把标签当字面污染。
- **`AuthCookieNames` 不放访客态设备 cookie**（见 12.9）。
- **交互式登录先暴露页面再导航**；导航黑洞时 `Cookies()`/`Eval()` 可能永不返回，须加超时盒。
- **代理 CDN 黑洞**：平台 CDN 可能 TCP 黑洞掉服务器出口 IP，直连时先端口预检快速判死，走代理时跳过预检。
- **`WHERE status` 守卫无处不在**：翻 success/failed、登录成功都带 `WHERE status=running`（或 waiting）守卫，兜住与僵尸回收/用户中断的竞态；`failRecord` 返回 `flipped` 决定是否触发失败转投（防双发）。
- **`captchaocr` 须 `CGO_ENABLED=1`**，否则走 stub 返回 `ErrNotCompiled`；模型用 `common_old.onnx`。
- **webp 图必须转 jpg 落盘**：部分编辑器（头条 ProseMirror/百家号旧 UEditor）校验后缀，webp 被静默丢弃；avif 标准库不支持，保留原样。
- **不另起表**：本子系统复用 `publish_records` 与 `platform_accounts`。若确需加字段，用 golang-migrate 配迁移文件，迁移号须严格大于真实最高号（先 `ls` 确认，别假设）。

> 完整的逐平台流程、各编辑器奇技、测试三件套写法，参见仓库内 `docs/selfmedia-browser-publisher-playbook.md`（这是给实现 agent 的权威 playbook，接新平台前必读）；百家号子包 `server/internal/domain/platform/baijiahao/publisher.go` 是标准样板，建议照抄其结构起步。

---

## 13. 计费、钱包、支付与分账子系统

本章面向购买源码后要做二次开发的研发团队，讲清本项目的资金内核：钱（充值/支付/提现）从哪进、算力（生成动作的计量单位）怎么扣、三方分账怎么拆、节点（独立部署的代理端）怎么经联邦回中心结算，以及媒体广场（向上游采购网发稿）的下单/对账。

> 资金类代码是整个系统里最不能出错的部分——所有改动都是「真金白银」。本章末尾的「二开提示/扩展点」与「踩坑清单」是历经多起生产资金事故沉淀下来的硬性不变量，二开必须逐条遵守。代码目录在 `server/internal/domain/` 下，相关子域：`credit` / `wallet` / `pricing` / `payment` / `meiti` / `batchpublish` / `convert` / `media` / `conversiongoal` / `lead`。

### 13.1 总览：双账本模型

系统采用「双账本」分离资金与计量：

| 账本 | 表 | 单位 | 用途 | 入口 |
|------|----|------|------|------|
| **credit（算力值）** | `credit_balances` / `credit_transactions` | 整数 | 计量「生成类」可计费动作：文章、图片、图片标注、AI 测评 | 余额兑换、平台/代理赠送、超管调账 |
| **wallet（余额）** | `wallet_balances` / `wallet_transactions` | 分（int64） | 真实资金：充值入口、媒体广场发稿、代理利润提现 | 微信/易支付等充值；代理分润入账 |

两套账本结构同构，遵循同一条铁律：**单行余额 + 只增流水**。

- **余额表**：每租户一行（`credit_balances` / `wallet_balances`），保存当前余额。
- **流水表**：只 INSERT、永不 UPDATE/DELETE，记录每一笔变动；`wallet_transactions` 还记 `balance_after` 便于对账。
- **扣减**用条件 `UPDATE ... WHERE 余额 >= amount` + 检查 `RowsAffected` 防超扣；**入账**用 upsert。

两个账本通过 `BuyCredits` 打通：把 wallet（分）按固定兑换率换成 credit（算力值）。兑换率 `credits_per_yuan`（默认 `1000`）存在 `system_settings` 的 `billing` 分类。`CreditsToCents` / `CentsToCredits` 仅用于**分账估值与展示**——唯一真实的资金动作是「代理分润入 wallet」。

相关文件：`credit/service.go`、`credit/models.go`、`wallet/service.go`、`wallet/models.go`。

`credit` 的 `biz_type` 常量（`credit/models.go`，已验证）：

```go
BizBuy                  = "buy"                  // 余额兑换算力入账
BizConsumeArticle       = "consume_article"      // 文章生成扣减
BizConsumeImage         = "consume_image"        // 图片生成扣减
BizConsumeImageAnnotate = "consume_image_annotate" // 图片标注扣减(独立动作)
BizConsumeMetric        = "consume_metric"       // AI 测评扣减
BizRefund               = "refund"               // 生成失败退还
BizAdminAdjust          = "admin_adjust"         // 超管手工调账
BizSignupGift           = "signup_gift"          // 注册赠送(平台/代理共用去重键)
BizGrantOut             = "agent_grant_out"      // 代理给客户充值:代理侧扣
BizGrantIn              = "agent_grant_in"       // 代理给客户充值:客户侧入
BizReclaim              = "customer_reclaim"     // 删客户:返还代理注资
```

`wallet` 的 `biz_type`：`recharge` / `buy_credit` / `media_publish` / `refund` / `agent_earning` / `withdraw` / `admin_adjust` / `grant_out` / `grant_in` / `reclaim`。其中 `TargetTenantID` 是**读时解析**的展示字段（GORM `-`，不落库）。

### 13.2 定价：三/四级档位与计费中枢

定价编排集中在 `pricing/service.go`（约 2500 行，是本子系统的中枢）。它把「一次可计费动作」翻译成「客户应付 + 三方分账」。

#### 可计费动作（action）

`pricing/models.go`（已验证）定义了四个并列动作：

```go
ActionArticle       = "article"
ActionImage         = "image"
ActionImageAnnotate = "image_annotate"  // 独立可计费动作
ActionMetric        = "metric"          // AI 测评
```

> **为什么 `image_annotate` 必须独立**：早期标注「借用」`image` 动作记账，导致节点回中心时 `node{license}:image` 桶与生图任务 `image_gen_jobs.id` 重号，被幂等逻辑当作重复请求吞掉，造成漏分账。教训：**每个独立动作必须独占自己的 credit biz、分账 event 与节点退款桶**。

#### 三/四级定价

`credit_pricing` 按 `action × level × scope_id` 存「每次该动作消耗多少算力」。`level`（已验证常量）：

| level | 含义 |
|-------|------|
| `cost` | 平台成本价 |
| `agent` | 代理进货价（批发） |
| `direct` | 直客售价（中心直接面向企业） |
| `agent_customer` | 代理对其客户的售价 |

`scope` 取 `platform`（全局档）或 `agent`（按代理覆盖）。

`SaveCreditPricing` 强制约束：`cost ≤ agent ≤ direct` 且 `agent_customer ≥ agent`——保证**超管不亏、代理有正利润**。

媒体走另一套 `PricingRule`（阶梯 `Tier`，`fixed` 分 / `percent` 整数），逐级累加：代理进货价之上再叠加对客户加价。

#### 三方分账 revenue_shares

一次消费拆成三项（写入只增表 `revenue_shares`）：

| 字段 | 计算 | 去向 |
|------|------|------|
| `PlatformCostCents` | 平台成本 | 账目（平台兜底成本） |
| `SuperProfitCents` | 进货价 − 成本 | 超管利润 |
| `AgentProfitCents` | 客户价 − 进货价 | 代理利润 → 入代理 `wallet`（`biz=agent_earning`，**可提现**） |

`settleTx`（`pricing/service.go:544`）在同事务内写 `revenue_shares` 行并把 `AgentProfitCents` 入代理 wallet。**超管利润用减法吸收折算尾差**，保证 `三项之和 ≡ gross`（报表自洽）。

核心入口函数（已验证签名）：

```go
func (s *Service) ResolveCreditConsume(tenantID int64, action string) RevenueSplit          // 只解析,不扣费
func (s *Service) ChargeCreditConsume(tenantID int64, action, refType string, refID, operatorID int64) (RevenueSplit, error)
func (s *Service) ChargeCreditConsumeTx(tx *gorm.DB, ...) (RevenueSplit, error)              // 同事务版
func (s *Service) ChargeMediaPublish(tenantID, baseCents int64, ...) (RevenueSplit, error)
func NewBillRefID() int64                                                                    // serve-time 计费锚
```

`NewBillRefID()`（`:61`）生成计费引用号；**它若 `rand` 失败返回 `0`，调用方必须中止生成，绝不退化成「无 ref 的免费调用」**（那会开白嫖口子）。

### 13.3 计费流程：中心 vs 节点

#### 中心（直营）扣费

```
ResolveCreditConsume 解析客户应付 + 分账
  → ChargeCreditConsume 在同一事务里:
       credit.DeductTx(扣客户算力)
       settleTx(写 revenue_shares + 代理利润入 wallet)
```

#### 节点（独立部署代理端）扣费 — saga

节点本地扣客户、再经联邦（fed）回中心扣代理批发，两步无法原子，用 saga 补偿：

```
① 本地 credit.DeductTx 扣客户算力 + 记本地分账
② fed.ConsumeCredit 回中心扣代理批发(从预扣池核销)
③ 若中心失败 → RefundByRef 冲销 ①
```

#### 节点预扣池 NodePrepaidPool（杜绝双扣的关键）

节点形态下，「代理额度」全链路**只扣一次**：

- 代理给客户充值时：1:1 从代理中心算力/余额转入**按代理聚合的预扣池**（`pool_credits` / `pool_cents`）。
- 客户消费时：只从池**核销零售价**、把差价利润结给代理中心钱包，**不再二次扣代理**。

核心不变式：**`池 == Σ 客户本地余额`**。

相关函数：`ReserveNodePrepaid`（`:988`，充值入池）、Release/Charge/Convert/Reclaim 全套，配套幂等记录 `NodeGrantRecord` / `NodeConvertRecord` / `NodeReclaimRecord`（客户端 `idemKey` + 三态 `pending/completed/rolled_back`）。崩溃续做靠启动期 `ReconcilePendingConverts` 对账。

### 13.4 支付（payment 域）：充值入账与查单双保险

`payment/service.go` 编排充值，支持微信 Native（`wechat.go`）、易支付（`yipay.go`）、支付宝（`alipay.go`）、银联（`unionpay.go`）。通道抽象在 `provider.go`：

```go
type Provider interface {
    CreatePay(...) (...)     // 下单
    VerifyNotify(...) (...)  // 回调验签
}
type OrderQuerier interface {  // 可选能力:接入查单双保险
    QueryOrder(...) (...)
}
```

#### 充值流程

```
CreateRecharge 下单 → 落 pending + 10min TTL
  → 用户扫码付款
  → 微信回调 HandleNotify(RSA 验签 + AES-GCM 解密 resource + 校金额)
     或 SyncOrder / SweepPendingOrders 主动查单兜底(QueryOrder 与回调同密钥)
  → applyPaid(唯一幂等入账出口)
     条件 UPDATE: pending|expired → paid (RowsAffected==1)
     + wallet.DepositTx(biz=recharge)
```

**关键设计：`applyPaid` 是回调与主动查单共用的唯一幂等入账出口。** 回调（notify_url）可能丢失 = 已付款却不到账（资金风险），故必须有主动查单兜底。`SweepPendingOrders` 周期扫 `90s ~ 2h` 内的未决单（**含 expired**）。

**`expired` 是纯 UI / 对账态，零资金风险**：到期只翻 UI 状态，绝不在 `maybeExpire` 里关上游单；`applyPaid` 接受 `expired → paid`，留 2h 查单回收窗口，绝不吞已付的钱。

新增支付通道：实现 `Provider`（必）+ `OrderQuerier`（建议，接入查单双保险）；在 `providerFactories` 注册 code；在 `AllChannelCodes` / `defaultChannelName` 登记。**入账仍走 `applyPaid` 唯一出口，不要另写入账逻辑。**

### 13.5 媒体广场（meiti 域）：外发下单与对账

`meiti` 是「向上游采购网发稿」的下单/审核/回调/对账编排。

#### 下单与审核

```
meiti.Place
  → 幂等闸门 hasActiveResourceOrder(防重复下单)
  → EnsureMediaBalance(前置余额闸门:先校验后建单!)
  → 同事务 Create record + ChargeMediaPublishTx(扣费分账)
  → AutoApprove 时 dispatchExternal 发上游

ApproveOrder(人工审核)
  → CAS 抢占 review_status(防 TOCTOU)
  → HasActiveCharge 校验有效扣费(净额>0,防零扣费免费发稿)
  → dispatchExternal
```

#### 外发不确定性处理（先投后退禁忌）

`dispatchExternal` 必须区分三种结果：

| 情况 | 判定 | 动作 |
|------|------|------|
| 明确业务拒单 | `errorCode` 非空（`isDefiniteRejection`） | **立即** `RefundByRef` 退款 |
| 传输级 / 5xx / 解析失败 | 不确定（可能已受理） | `markExternalUncertain` **保扣待对账**，绝不退款 |

`applyExternalStatus` 有两道守卫：

- **终态单调守卫**：防乱序回调把终态回退。
- **守恒守卫**：已退款订单收到「已发布」回执，绝不静默翻成功（那是平台白发钱）——记 `published_after_refund` 异常。

#### 上游协议（protocol.go）

出站：`data → PHP serialize → AES-256-CBC(key=app_key, PKCS7) → base64 → {iv,value} → base64 → md5 签名`，POST urlencoded。入站逆运算 + **强制验签**（空 `sign` 一律拒，常数时间比较）。项目自实现了 PHP serialize/unserialize（中文按 UTF-8 字节计长）。

回调入口 `notify.go`：资源变更/进度/回执/退单终审/改稿；`decryptForm` 先校 `app_key` 再解密。节点订单（`customer_order_id ≥ 1e9` 命名空间）入队 `outbox` 由节点拉取转发。

#### 退款冲销（RefundByRef）

```
RefundByRef → refundLocalByRef(取该 ref 全部分账行求净额)
  → netCredits>0 退算力  否则  netCents>0 退钱包  (互斥!)
  + 回收代理收益(尽力)
  + 写反向负额分账使净额归零
```

### 13.6 批量自动发布与节点升级

**批量发布**（`batchpublish/service.go`）：生成 worker `CreateIntent` 写 `pending`（batch+article 幂等）→ `ReconcileOnce` 扫 → `processOne` 等配图齐 → **原子认领 `pending → placing`（防重投双扣）** → `meiti.Place` + `selfmedia.Dispatch` → `finalize` / `retryOrFail`。

**节点升级为独立中心**（`convert/convert.go`）：`Probe` 探测 → `ValidateMasterKey`（试解密本地密文硬校验）→ `ApplyConvert` 数据订正。

**图片标注计费**（`media/service.go`）：`ClaimForFirstAnnotation` 用 DB 条件 `UPDATE` + `RowsAffected==1` 作**唯一计费凭证**，防并发下两路径各扣一次。

### 13.7 加密与多租户

- 敏感字段（`api_key`、提示词正文等）用 **AES-256-GCM**，`master_key` 在 `config.yaml`（权限 600），**带 AAD 做域分隔**（如 `prompt-template`，防跨域密文互解）。`master_key` 绝不下发节点。
- 多租户铁律：除 `organizations` 外所有业务表带 `tenant_id`；handler 一律用 JWT `claims.TenantID` 覆盖请求体里的 `tenant_id`，绝不信任前端。
- 新增业务表须挂 `seq_no` 钩子（每租户展示序号，`tenant_seq_counters` 原子分配）。

### 13.8 二开提示 / 扩展点

**新增一个可计费动作的完整清单**（缺一即漏账或白送）：

1. `pricing/models.go`：加 `ActionXxx` + `EventCreditXxx` 分账事件常量；
2. `credit/models.go`：加 `BizConsumeXxx`；
3. `pricing` 的 `creditConsumeEvent` / `creditConsumeBiz`：加 `switch` 分支映射；
4. 写迁移**种子全局算力档** `credit_pricing`（`cost`/`agent`/`direct` 三档 + 可选 `agent_customer`）——铁律「**新动作必有种子价，否则白送**」；
5. `SeedAgentDefaults` 的 `defaultAgentCustomerCredit` 加默认对客户档；
6. `AgentMarkup` / `AgentCustomerPricing` 遍历的 action 列表加入新动作。

**扣退必须成对**：每个扣费点都要有对应 `RefundByRef` / `refundLocalByRef` 路径，按同一 `(refType, refID)` 幂等；节点动作的退款 kind 要在 `RefundByRef` 的 `switch` 里映射到正确的 `node{license}:xxx` 桶（独立动作须独占桶）。

**新增节点跨网络资金操作**：照 `NodeGrantRecord` 模式建幂等记录（`idemKey` 唯一 + 三态 saga）；中心侧 `ensurePoolRowLockedTx` 行锁必须**先于**幂等 Count（避开 REPEATABLE READ 快照陷阱）；启动期加 Reconcile 续做 pending。

**迁移规范**：当前最高号是 `0129`（已 ls 确认）。新迁移号必须**严格大于**最高号，golang-migrate 对跳号/低号会**直接跳过不执行**；up/down 必须成对。`server/release/source` 是 `deploy.ps1` 重新生成的产物，**改 Go 代码只改活动 `server/internal`，绝不手动双写 release/source**。

### 13.9 踩坑清单（生产事故沉淀，逐条都是钱）

| 坑 | 正确做法 |
|----|----------|
| **退款互斥** | `refundLocalByRef` 第 1 步必须 `netCredits>0 退算力 else if netCents>0 退钱包`。算力扣费行 `GrossCredits>0` 且 `GrossCents>0`（后者仅账目折算，钱包从未被扣）；写成两个独立 `if` 会向钱包注入从未扣过的余额 = **凭空造钱**。 |
| **先扣费闸门** | 媒体投放必须先 `EnsureMediaBalance` 再建单，堵「先建单后扣费」产生的免费孤儿单；`Approve/Reject` 用 `HasActiveCharge`（净额>0）+ CAS 抢占 `review_status`。 |
| **先投后退禁忌** | 外发响应不确定（传输级/5xx/解析失败）绝不立即退款，走 `markExternalUncertain` 保扣待对账；只有明确业务拒单（`errorCode` 非空）才退。 |
| **幂等净额口径** | `HasActiveCharge` / `refundLocalByRef` 用 `SUM(gross_*)` 净额判断，不能用「存在任一负额行即跳过」，否则 charge→refund→重试 charge 会漏退/漏判。 |
| **预扣池行锁顺序** | `ensurePoolRowLockedTx`（FOR UPDATE）必须先于幂等 Count；首充无池行须先 OnConflict-DoNothing 建零行再锁。 |
| **微信参数** | `time_expire` 必须北京时区 `+08:00`（UTC 宿主机输出 `Z` 会被微信拒单）；`code_url` 绝不 encode；`api_v3_key` 须恰 32 字节。 |
| **expired 态** | 绝不在 `maybeExpire` 里关上游单；查单窗口必须纳入 expired，否则回调丢失时永不入账。 |
| **回调验签** | 空 `sign` 一律拒（不留免验签后门）；比较 `app_key` 前双方 `TrimSpace`（出站 `normalizeAESKey` 容忍尾随空白，入站严格比较会误拒全部回调）。 |
| **批量发布防双扣** | `processOne` 先原子认领 `pending→placing`；`Place` 对单条失败不返回 error 而塞 `res.Skipped`，`len(res.Created)==0` 时绝不标 `Placed`。 |
| **NewBillRefID 失败** | 返回 0 时调用方必须中止生成，绝不退化成无 ref 的免费调用。 |
| **赦免前置** | `AmnestySeedPool` 把全部本地客户余额一次性入池，必须在任何新模型充值/兑换之前（`HasNodePrepaidActivity` 为假），否则池翻倍、平台兜底。 |
| **图片标注并发** | 用 `ClaimForFirstAnnotation` 的 DB 条件 UPDATE `RowsAffected==1` 作唯一计费凭证，内存 `firstTime` 快照在并发下会各扣一次。 |

---

## 14. 构建、打包、部署与节点分发

本章面向购买源码后要自行二次开发、部署运维的研发团队，讲清楚四件事：本地把系统跑起来、把中心打成发布包、把代理独立节点装好、以及节点如何一键升级。本系统有两条彼此独立又相互衔接的打包路线，先建立整体认知再看命令。

### 14.1 总体架构：两条打包路线 + 三端 SPA

整个分发体系由两条打包路线组成：

| 路线 | 触发者 | 工具 | 产物 | 何时跑 |
| --- | --- | --- | --- | --- |
| ① 中心发布包（离线） | 开发机（人工） | `server/deploy.ps1`（Windows PowerShell） | `geo-system-release.tar.gz`（宝塔/裸机/systemd 通用，**随包带 `source/`**） | 每次发版在开发机执行 |
| ② 节点发布包（在线现编现打） | 运行中的中心进程（超管点按钮） | `server/internal/domain/node/release.go` 的 `ReleaseService` | `geo-node-<ver>.zip` | 中心装好 Go 工具链后，后台一键打包 |

核心衔接点：路线 ① 把整个 server 模块源码闭包（`go.mod`/`go.sum` + `cmd`/`internal`/`pkg` + 三端已 build 的 `dist` + `go mod vendor` 离线依赖）一并塞进发布包的 `source/` 目录；中心装好以后，路线 ② 直接用这份 `source/` 在线 `go build` 出节点二进制——把「中心对接地址 / node 形态 / 版本号」用 `ldflags` 编进二进制（超管管控，代理改不了）。

> 关键认知：`server/release/source/` 是 `deploy.ps1` 重生成的**产物快照**，不是手改输入。改 Go 逻辑只改活动的 `server/internal | cmd | pkg`，`deploy.ps1` 会重新拷贝；切勿手动双写陈旧快照。

**三端 SPA 与 go:embed**。系统有三个独立 Vite SPA，分别服务三类角色：

| SPA 目录 | 角色 | 嵌入指令位置 | 注入 app 层 |
| --- | --- | --- | --- |
| `admin-web` | 超级管理员（中心） | `server/cmd/geo-server/main.go` 三处 `//go:embed admin-web/dist` | `app.SetAdminFS` |
| `portal-web` | 企业客户 | `//go:embed portal-web/dist` | `app.SetPortalFS` |
| `agent-web` | 代理（中心专属） | `//go:embed agent-web/dist` | `app.SetAgentFS` |

`deploy.ps1` build 三端后把产物拷到 `server/cmd/geo-server/<app>/dist`，再由 `main.go` 的 `//go:embed` 嵌入二进制。注意 app 包本身**不持** `//go:embed` 指令，而是通过 `server/internal/app/embed.go` 的 setter/getter 接收，目的是避免对源码目录布局的耦合与 import cycle。

### 14.2 本地开发运行

本地开发不必走打包流程，分别启动后端与三端前端即可。

**前置依赖**：Go（版本须 ≥ 源码 `go.mod` 声明）、Node ≥ 18、MySQL、Redis。内置 embedding 后端需要 CGO（见 14.6）。

```bash
# 1) 后端：复制配置并填写 DB/Redis/密钥，然后用 -config 启动
cd server
cp configs/config.example.yaml configs/config.yaml   # 按需填库/Redis/master_key 等
go run ./cmd/geo-server -config configs/config.yaml   # 默认监听 :8200

# 2) 前端：三端各自起 dev server(以 admin-web 为例)
cd admin-web && npm install && npm run dev
# portal-web / agent-web 同理
```

开发期前端走各自的 Vite dev server（代理到后端 `:8200`）；只有打包时才会被 build 成静态 `dist` 嵌入二进制。`geoctl` 运维 CLI 也可本地构建运行：

```bash
cd server
go run ./cmd/geoctl version            # 打印版本信息
go run ./cmd/geoctl convert-from-node  # 节点降为独立中心(见 14.8)
```

> 二开提示：`server/cmd/` 下除 `geo-server`、`geoctl` 外，还有 `shotdbg`/`shotprobe`/`verifypub`/`minttoken`/`captcha-probe` 等一次性诊断/取证工具。它们**铁律「发布前必删、不进发布包」**（`minttoken` 还硬编码 jwt secret）。路线 ② 的 `release.go` 只 build `./cmd/geo-server` 与 `./cmd/geoctl`，天然不含这些工具；但你在本地新增类似调试工具时，务必同样隔离。

### 14.3 中心发布包构建（deploy.ps1）

在开发机的 Windows PowerShell 中执行：

```powershell
cd E:\yxj_geo\geo_system\server
.\deploy.ps1                       # 默认 Version=0.7.0, Tag=v0.7.0, linux/amd64
.\deploy.ps1 -SkipFrontend         # 跳过三端 npm build(复用上次 dist)
.\deploy.ps1 -SkipSource           # 不带 source/(产出纯二进制包,中心将无法现编现打节点)
```

脚本流水线（函数名与实际一致）：

| 阶段 | 函数 | 关键动作 |
| --- | --- | --- |
| 依赖检查 | `Check-Deps` | 校验 node ≥ 18 / go / `%SystemRoot%\System32\tar.exe`（需 Windows 10 1803+） |
| 前端构建 | `Build-Frontend` | 三端 `npm build`，并在各 `dist` 根写 `.distfiles` 清单（见 14.5） |
| 后端构建 | `Build-Server` | 探测 zig 决定是否开 CGO 交叉编译 `geo-server`；`geoctl` 固定 `CGO_ENABLED=0`；注入 version `ldflags` |
| 组包 | `Pack-Release` | storage 骨架 + `config.example.yaml` + `deploy/` 参考 + `start/stop/restart.sh` + README + `Pack-Source`（带 vendor） |
| 打 tar | — | `tar.exe -czf geo-system-release.tar.gz -C release .` |

**发版改版本**：只改脚本顶部 `param()` 中的 `$Version` 与 `$Tag` 两行（SemVer：bug fix→patch / 新功能→minor / 破坏性→major）。

产出 `tar.gz` 解压后的目录结构（节选）：

```
geo-server              # 主二进制(三端 SPA 已 embed)
geoctl                  # 运维 CLI
config.example.yaml     # 配置参考,复制为 config.yaml 填写
start.sh stop.sh restart.sh   # Linux 启停(后台运行 + PID 文件 + 日志)
storage/                # logs / tmp / uploads / vectors / releases 子目录骨架
deploy/                 # 自有域名 HTTPS 参考(nginx 站点 + acme 脚本),不自动应用
source/                 # server 模块源码 + 三端 dist + vendor(供中心现编现打节点)
README*.md
```

> 文本编码命门：`deploy.ps1` 所有文本用无 BOM UTF-8 写出，`.sh` 强制 LF，`.distfiles` 用 LF 分隔。`release.go` 侧仍保留 `stripBOM` 兜底（防 PowerShell 5.1 的 `Set-Content -Encoding UTF8` 误带 BOM）。

### 14.4 中心服务器安装与启动

把 `geo-system-release.tar.gz` 上传到服务器解压，按 README 配置启动：

```bash
tar -xzf geo-system-release.tar.gz -C /www/geo
cd /www/geo
cp config.example.yaml config.yaml      # 填写 DB / Redis / 密钥 / master_key
bash start.sh                           # 后台运行,写 geo-server.pid + geo-server.log
# 重启 / 停止
bash restart.sh    # 或 bash stop.sh && bash start.sh
bash stop.sh
```

随后浏览器访问安装向导完成建库与三角色初始化。中心装好 Go 工具链（或用后台「自动安装 Go 工具链」，见 14.7）后，即可在超管后台一键打包节点。

### 14.5 .distfiles 清单与陈旧产物清理

tar 是「覆盖式」解压，**不删旧文件**。若不治理，`source/cmd/geo-server/<app>/dist/assets` 会逐版累积旧 Vite hash bundle，被 `//go:embed` 整棵嵌入，导致节点包单调膨胀。治理机制：

- `deploy.ps1` 每次干净 build 后，在各端 `dist` 根写 `.distfiles`（本次产物的权威相对路径清单，LF、无 BOM）。`go:embed` 默认忽略点文件，故 `.distfiles` 本身不被嵌入。
- `release.go` 的 `pruneStaleEmbedAssets()` 在打节点包前据清单删除不在内的文件（fail-open：无清单跳过、点文件跳过、去 BOM）。

> 这与「孤儿迁移撞号」同根（都是覆盖式解压留旧文件），见 14.9。

### 14.6 CGO 与内置 embedding 模型

内置 embedding 后端（`fastembed-go` → `onnxruntime_go`）带 `//go:build cgo`。**若 `CGO_ENABLED=0` 编译，会编出 stub**，装机最后一步报「未编译进 embedding 后端」。两条打包路线对 CGO 的保证强度不同：

| 二进制 | CGO | 原因 |
| --- | --- | --- |
| `geo-server`（节点，`release.go` 构建） | **恒开 CGO，fail-fast 绝不出 stub** | 需要内置 embedding；`cgoToolchain` 找不到可用 C 编译器即返回错误中止构建，已废除历史的 `cgo_enabled` 开关（曾因 config 写死 false 救不了） |
| `geo-server`（中心，`deploy.ps1` 构建） | **探测 zig 决定**：zig 在场 → `CGO_ENABLED=1` 启用内置 embedding；zig 缺失 → `CGO_ENABLED=0` 回落 stub（打印警告） | 中心 `Build-Server` 走的是 zig 探测路径（deploy.ps1 第 173-202 行），无 zig 时显式 `$env:CGO_ENABLED = "0"` 并告警，照常产出二进制；故中心包若在无 zig 的开发机上打出，内置 embedding 为 stub，需依赖外部 embedding 或在打包机装好 zig |
| `geoctl` | **恒 `CGO_ENABLED=0`** | 无 onnxruntime 依赖，纯 Go 出更小、跨平台更稳的二进制 |

跨平台 CGO 用 zig 作 C 编译器，但 Go cgo 把 `CC` 当**单个可执行文件** exec、不接受带空格的命令，故必须落到**无空格路径的 wrapper**：

- `deploy.ps1` 在 zig 同目录写 `zcc.bat` / `zcxx.bat`（内容形如 `@zig cc -target x86_64-linux-gnu %*`）。
- `release.go`（节点构建）的 `cgoToolchain` 解析优先级为「原生 gcc/clang → zig 回落（`ensureZigWrappers` 写 `.cgo-wrappers/zcc-<triple>.bat/.sh`）→ fail-fast」，**绝不静默出 stub**。

### 14.7 自动安装 Go 工具链

`vendor` 只免去依赖联网、**不免** Go 工具链版本要求（须 ≥ 源码 `go.mod`）。宿主 Go 偏低时，用中心后台「自动安装 Go 工具链」（`server/internal/domain/node/toolchain.go`）：

- 取官方 sha256（`golang.google.cn` / `go.dev` 的 `?mode=json`）→ 镜像源下归档 → 校验 → 安全解压（防解压炸弹 / zip-slip）到 `storage/toolchain/go` → `go version` 验证。
- 版本从源码 `go.mod` 推断；`resolveGoBin` 优先用中心自动安装的托管工具链（`storage/toolchain`），未安装时才回落到 PATH/config 指定的 go，并锁 `GOTOOLCHAIN=local` 保证离线确定性构建。这样可避免宿主上更旧的 go 屏蔽刚装好的这套。
- `release.go` 检测 `source/vendor/modules.txt` 在场才加 `-mod=vendor`。

### 14.8 节点发布包：现编现打与放量闸门

超管在后台点「打包节点」，触发 `ReleaseService`（`server/internal/domain/node/release.go`）：

```
StartBuild(version, notes, changelog, centralAPI, builtBy)   # 版本唯一性 + busy 检查 → 建 building 记录
  └─ go runBuild(...)                                        # 自兜 panic,12min ctx
       └─ buildPackage(...)
            1. db.ValidateSourceMigrations(SourceDir)        # 迁移撞号 fail-fast(见 14.9)
            2. pruneStaleEmbedAssets()                       # 据 .distfiles 删陈旧 dist
            3. go build ./cmd/geo-server (恒 CGO,-mod=vendor,注入 ldflags)
            4. go build ./cmd/geoctl   (CGO_ENABLED=0)
            5. 组随包文件 + deploy 资产 → zipDir → sha256
       → 记录转 ready
```

产物文件名形如 `geo-node-<ver>.zip`。**放量闸门**：构建完成（`ready`）的包对节点**不可见**，须超管显式 `SetDistributable(version, true)` 开启分发。`Latest()` 只返回 `status=ready AND distributable=true` 的最新包——节点 `CheckUpdate` 拿到的即此。配合 `UpdateChangelog` 可在构建后、放量前再敲定对外更新文案，体现「打包 → 内部验证 → 敲定文案 → 放量」流程。

> 中心包与节点包的 `ldflags` 口径必须对齐，否则节点版本上报为空。

### 14.9 迁移撞号 fail-fast

迁移号必须**严格大于**当前真实最高号（先 `ls` 别假设）；golang-migrate 会跳过更低号。`server/internal/infra/db/embed.go` 用 `//go:embed migrations` 把 SQL 嵌入二进制，`MigrationsFS()` 给 `geoctl` 复用同一份。配套 `ValidateSourceMigrations`（`release.go` 打包前调用）做 fail-fast 查**撞号**（不查断号）。

> 根因与坑：tar 覆盖式解压不删旧文件 → 孤儿迁移随 `go:embed` 进节点包 → 安装向导 iofs 阶段报 `duplicate migration`，**连库前就起不来**。发版加迁移务必先确认最高号。

### 14.10 节点一键升级（OTA）

节点从中心拉「可分发」版本自更新，逻辑在 `server/internal/domain/node/update.go` 的 `UpdateService`：

```
CheckUpdate()                       # 向中心查可分发版本,与当前版本不同则 HasUpdate
StartUpdate() → runUpdate(latest):
  1. DownloadRelease(带进度)
  2. sha256 校验(中心给的校验和)
  3. unzipTo staging(防 zip-slip:Rel 校验落 dest 内;剥 setuid/setgid/sticky 位)
  4. 备份当前二进制
  5. preflightStaged 跑 -version 预检(挡坏二进制)
  6. Linux/macOS: atomicReplace(rename) → restartInPlace(原地 exec)
     Windows:     生成 update-apply.ps1,phase=manual 提示人工
  7. writeResult → 重启后新进程 loadLastResult 回显结果
```

**Linux/macOS 原地重启**（`update_unix.go`）：
- `atomicReplace` 用 `rename`（原子，旧进程持旧 inode），**绝不能 `cp` 覆盖**运行中二进制（会 ETXTBSY / 损坏）。
- `ReExecInPlace` 用 `syscall.Exec` 原地换映像，**PID 不变**，绕开宝塔守护双管理冲突。成功后**永不返回且 defer 不执行**，故必须先优雅停机（排空 in-flight + 关 DB/Redis）再 exec；exec 后无法回滚，所以替换前必跑 `-version` 预检。app 启动时通过 `SetRestartTrigger` 注入「优雅停机 ShutdownTimeout 后 ReExecInPlace」的闭包（见 `server/internal/app/app.go`）。

**回落 bash 升级器**（`templates.go` 的 `nodeUpdateApplySh`）应对宝塔/supervisord：

| 坑 | 处理 |
| --- | --- |
| 宝塔默认无进程守护，geo-server 收 SIGTERM 优雅退出（exit 0）→ supervisord `autorestart=unexpected` / systemd `Restart=on-failure` 都不拉起 | 改成**显式** `supervisorctl restart <target>` / `systemctl restart`，绝不用 `supervisorctl restart all`（会炸整机其它 app） |
| `stop.sh` 只认 `geo-server.pid`，杀不到宝塔/面板拉起的旧实例 | `stale_pids` 按 `/proc/<pid>/exe` 带 ` (deleted)` 后缀**精确杀**旧实例 |
| systemd `KillMode=control-group` 会把同 cgroup 的 updater 一并杀掉（`setsid` 只换会话不换 cgroup） | 先 `systemd-run` 逃逸到独立 scope |
| 完成判定 | 以 `/api/v1/version` 比对版本；杀不动则落 `phase=manual` 提示手动重启 |

`update_unix.go` 的 `detachSysProcAttr` 用 `Setsid` 让 bash 升级器脱离进程组。`reentryStaleAfter=15min` 防卡死锁死；重启后新进程 `loadLastResult` 用「结果版本 == 当前版本」二次确认回显成功。

**Windows 节点**：前台 `.exe` 运行中无法覆盖，OTA 只到「下载 + 校验 + 解压 + 备份」，写 `.update\update-apply.ps1` 进入 `UpdateManual` 阶段提示人工执行。

> 升级脚本改动命门：`templates.go` 的 `nodeUpdateApplySh` / `nodeUpdateApplyPs1` 是 Go 反引号常量，改动**编进二进制**，故「本次升级仍跑旧脚本、下版起生效」。新增随包文件须同步三处：`deploy.ps1`（中心）、`release.go` 的 `buildPackage` stageFile 列表、`update.go` 的 `refreshSideFiles`。

### 14.11 节点降级为独立中心（geoctl convert-from-node）

`geoctl convert-from-node`（`server/cmd/geoctl/convert.go`）把已部署的独立节点就地升级为完整独立中心，保留企业/客户数据：

```bash
./stop.sh
# 换上中心版二进制(geo-server / geoctl)
./geoctl convert-from-node --dry-run         # 先演练
./geoctl convert-from-node --yes             # 实际执行
#   可选: --force / --port <port>
./start.sh
```

流程：读 config 的 `master_key` 试解密校验 → `ProbeConvert`（须已安装、非 dirty）→ `ApplyConvert`（前向迁移 + 企业 `parent_agent_id` 归 0 转直属 + 删除解不开的系统模板，单事务）→ 改写 config（`node` → `central`、清 `license_key`）。

### 14.12 自定义域名 TLS 随包资产

发布包随附「客户自有域名 HTTPS」资产，中心版与节点版口径不同但逻辑一致：

| 维度 | 中心版 | 节点版 |
| --- | --- | --- |
| 位置 | `deploy/`（参考，不自动应用） | `deploy_assets.go` 内联，打进节点 zip 的 `deploy/` |
| 后端端口 | 8200（宝塔路径） | 8300（geo-node 目录） |
| nginx 站点 | `deploy/nginx/geo-nginx-stock.conf`（A 块自家静态证书 / B 块客户变量证书） | `internal/infra/nginx` 渲染器生成 |
| acme 脚本 | `deploy/scripts/geo-cert-setup.sh` + `geo-cert-cron.sh`（cron 每 10 分钟） | `geo-cert-setup.sh` + `geo-cert-cron.sh` 内联 |

运行时流程：客户配 CNAME 指向靶点 → portal 填域名 + ICP 校验 → 发布官网 → geo-server 运行时 reconciler 维护 nginx `server_name` 清单（`geo-customer-domains.conf`）+ reload（秒级）→ acme cron 在 10min 内从后端 `/api/v1/public/tls-pending` 拉待签清单签发（Let's Encrypt 主、ZeroSSL 备，HTTP-01 webroot）落 `CERT_DIR/<域名>/{fullchain,privkey}.pem` → https 由 nginx 变量证书直接服务。

> 证书命门：变量证书由 nginx www worker **握手时现读**，私钥须 `chmod 0644`（0600 会握手 internal error），且 acme 续期会把私钥重置回 0600 故每次续期后都要再 chmod。共享 IP 时自定义域名站点**不要**加 `default_server`。

### 14.13 二开提示与扩展点

| 场景 | 操作 | 坑 |
| --- | --- | --- |
| 新增 `geoctl` 子命令 | `cmd/geoctl/` 加 `xxx.go` 返回 `*cobra.Command`，`main.go` 用 `root.AddCommand` 注册 | 迁移/重置密码可复用 `db.MigrationsFS()` 与 convert 的 `config.Load` / `db.Open` 模式 |
| 发版改版本 | `deploy.ps1` 顶部 `$Version` + `$Tag` 两行 | 若加新 storage 子目录，`deploy.ps1` 的 Pack-Release storage 骨架循环与 `release.go` buildPackage 的 storage 骨架两处都要补，保持中心包/节点包对齐 |
| 改节点升级脚本 | 改 `templates.go` 的 `nodeUpdateApplySh/Ps1` 常量 | 改动编进二进制，本次升级仍跑旧脚本、下版起生效；新增随包文件须同步 deploy.ps1 / release.go stageFile / update.go refreshSideFiles 三处 |
| 新增前端 embed app | `main.go` 加 `//go:embed` + Set/GetFS；`deploy.ps1` 加 Build-SPA + EmbedDir 变量；Pack-Source 的 dist 在场检查也要覆盖 | 否则中心 `go build` 失败 |
| 接入新平台自有域名/nginx | 中心改 `deploy/nginx` + `deploy/scripts`；节点须同步 `deploy_assets.go` 内联常量（端口 8300、geo-node 路径）+ `internal/infra/nginx` 渲染器 | 二者口径必须一致：安装向导写的 config 路径 = 随包模板路径 |
| 一次性诊断工具 | `cmd/` 下 shotdbg/shotprobe/verifypub/minttoken/captcha-probe | **发布前必删、不进发布包**；新建同类工具时同样隔离，且不要硬编码任何 secret |

---

## 15. 二次开发实操手册（Cookbook）

本章是面向"已购源码、首次接触本项目、要自行二次开发"团队的实操配方集。每个配方给出分步骤 + 代码/命令骨架 + 验收自测要点。所有路径、函数名、字段名均以仓库现状为准（截稿时迁移最高号为 `0129`，下一号即 `0130`）。

> 贯穿全章的"硬性不变量"在每个配方里都会以 **⚠ 红线** 标出——这些都是历经生产事故沉淀的铁律，二开必须遵守，否则会造成资金错账、租户越权、节点绕过门禁、升级死循环等严重后果。

---

### 15.0 先决条件与项目布局速览

```
geo_system/
├── server/                         # Go 单体后端
│   ├── cmd/geo-server/main.go      # 入口:go:embed 三套前端 dist + 启动 App
│   ├── cmd/geoctl/main.go          # 运维 CLI(version / convert-from-node)
│   ├── internal/
│   │   ├── app/                    # 装配 + 路由(app.go / spa.go / middleware / handlers / errcode)
│   │   ├── domain/                 # 业务域(article/generation/llm/pricing/credit/wallet/payment/meiti/selfmedia/platform/...)
│   │   ├── infra/                  # db(gorm+migrate) / redis / browser / llm 适配器
│   │   ├── pkg/                    # seqno 等公共小包
│   │   └── render/inlinestyle/     # 外发行内样式注入
│   └── release/source/             # ⚠ 产物!deploy.ps1 重生成,绝不手改(见 15.3)
├── portal-web/   (base=/portal/, dev:5174)   # 企业门户 SPA
├── agent-web/    (base=/agent/,  dev:5175)   # 代理控制台 SPA(中心专属)
├── admin-web/    (base=/admin/,  dev:5173)   # 超管+节点后台 SPA
└── docs/                            # selfmedia-browser-publisher-playbook.md 等
```

技术栈：后端 Go + gin + gorm + golang-migrate + go-rod；前端 Vue3 + Vite5 + ant-design-vue4 + Pinia + UnoCSS；存储 MySQL 5.7 + Redis；前端三套 SPA 经 `//go:embed` 编进同一个二进制。

---

### 15.1 配方一：搭建本地开发环境并跑起来

**目标**：在本机把后端 + 三套前端跑起来，能登录、能调通 `/api/v1/.../me`。

#### 步骤

1. **准备依赖服务**（MySQL 5.7、Redis）。MySQL DSN 必须带 `multiStatements=true` 与显式 `collation`（迁移是多语句脚本，且防中文 `Error 1366`），这一点由安装向导 `install.writeConfig` 强制写入。

2. **后端：编译并启动**（Windows PowerShell）。

```powershell
# 进 server 目录,首次拉依赖
cd E:\yxj_geo\geo_system\server
go mod download

# 字符验证码 OCR 依赖 cgo(onnxruntime),需要 gcc/zig 工具链;
# 若本地暂不需要自媒体验证码识别,可不开 CGO,会自动走 ocr_stub 回落人工
$env:CGO_ENABLED = "1"
go build -o geo-server.exe ./cmd/geo-server
.\geo-server.exe
```

   - 启动时 `app.New()` 会连库 → 无条件调 `db.AutoMigrate(gdb)` 把 pending 迁移跑到最新（`ErrNoChange` 忽略）。**所以新迁移随新二进制启动即自动生效，无需手动执行。**
   - 首次部署走安装向导：浏览器开 `/admin` → 未安装跳 `/install` 填库连接 → 走 `RunMigrationsRaw` 初始化 schema 与超管账号。

3. **前端：dev 模式热更**（各自独立终端）。`vite.config.ts` 已把 `/api` 代理到 `localhost:8200`（portal 带 `ws:true` 供 AI 测评 viewer 的 WebSocket）。

```powershell
cd E:\yxj_geo\geo_system\portal-web ; npm install ; npm run dev   # :5174
cd E:\yxj_geo\geo_system\admin-web  ; npm install ; npm run dev   # :5173
cd E:\yxj_geo\geo_system\agent-web  ; npm install ; npm run dev   # :5175
```

4. **生产形态构建**（dist 被 `go:embed` 进二进制，改前端必须重 build + 重编 Go 才在二进制里生效）：

```powershell
cd E:\yxj_geo\geo_system\portal-web ; npm run build   # vue-tsc + vite build → dist/
# admin-web / agent-web 同理,然后重新 go build geo-server
```

#### 验收/自测要点

- `GET /api/v1/install/status` 返回 `installed:true`、`is_node` 字段正确。
- 三端分别能登录：`/admin`(super_admin)、`/portal`(org_admin/org_user)、`/agent`(agent_admin/agent_user)，**三套 cookie 互相独立**（`geo_admin_token` / `geo_portal_token` / `geo_agent_token`，三者命名一致都带 `_token` 后缀），同一浏览器可同时持多端会话。
- 鉴权走 cookie（axios `withCredentials:true`），**无 `Authorization` header、无 localStorage token**——若你在 DevTools 找 token 是找不到的，这是设计。

---

### 15.2 配方二：新增一个后端 API（domain service → handler → app.go 注册）

以"给企业门户新增一个只读统计接口 `GET /api/v1/portal/foo/summary`"为例。本项目 handler 是**薄壳**：只做参数解析 + 调 service + 返回 JSON，业务逻辑全在 domain 层。

#### 步骤

**(1) domain service**：在 `server/internal/domain/foo/service.go` 写业务。

```go
package foo

type Service struct{ db *gorm.DB }

func NewService(db *gorm.DB) *Service { return &Service{db: db} }

// 所有查询必须按 tenantID 过滤——这是多租户隔离的唯一保证(无全局注入中间件)
func (s *Service) Summary(ctx context.Context, tenantID int64) (*SummaryDTO, error) {
    var out SummaryDTO
    err := s.db.WithContext(ctx).
        Model(&SomeModel{}).
        Where("tenant_id = ?", tenantID).
        // ...聚合...
        Scan(&out).Error
    return &out, err
}
```

**(2) handler**：在 `server/internal/app/handlers/foo.go` 写薄壳。

```go
type FooHandler struct{ Svc *foo.Service }

func (h *FooHandler) Summary(c *gin.Context) {
    cl := middleware.MustClaims(c)            // 取 JWT claims(含 TenantID/UserID/Role)
    out, err := h.Svc.Summary(c.Request.Context(), cl.TenantID) // ⚠ 用 claims.TenantID,绝不信前端传值
    if err != nil {
        errcode.JSON(c, http.StatusInternalServerError, err)   // 统一错误出口(自动翻译 MySQL 错误)
        return
    }
    c.JSON(http.StatusOK, out)
}
```

**(3) 在 `app.go` 装配 + 注册路由**：

```go
// New() 内,按依赖顺序构造 service(若被早构造组件依赖,用 SetXxx setter 打破循环)
a.fooSvc = foo.NewService(gdb)

// registerRoutes() 内,portalG 块(已叠加 Auth + TenantGate,无需重复鉴权)
fooH := &handlers.FooHandler{Svc: a.fooSvc}
portalG.GET("/foo/summary", fooH.Summary)
```

   - 若是**高风险对外/扣费动作**（如发起媒体投放），额外挂证书门禁：`portalG.POST("/foo/place", middleware.CertVerifiedGate(a.tenantSvc), fooH.Place)`。
   - 若是**中心专属功能**（代理管理、支付通道、分账等），**必须包在 `if !isNode { ... }` 里**注册（后端硬 404 门禁），并同步 admin-web 的 `CENTRAL_ONLY_KEYS`；节点专属包在 `if isNode {}`。

**(4)（可选）自定义错误码**：在 `app/errcode/friendly.go` 的 `Translate` 加分支返回 `(code, 中文msg)`，并在前端 `src/api/client.ts` 的 `FRIENDLY_BY_CODE` 同步。

#### 验收/自测要点

- 未登录访问返 401（拦截器派发 `geo:unauthorized` 事件跳登录）；角色不符返 403。
- 用 A 企业 token 调用绝拿不到 B 企业数据（手动把请求体里塞 `tenant_id` 也无效，因为用的是 `claims.TenantID`）。
- 节点形态（`is_node=true`）下，中心专属接口直接 404（不是软失败）。

> **二开提示**：成功响应**无统一信封**——有的裸对象、有的 `{items,total}`、有的 `{ok:true}`。新接口沿用就近约定即可，不要强行统一旧接口。路径 id 一律用 `parsePositiveID` 校验防 0/-1/非法越权。

---

### 15.3 配方三：新增 / 修改数据库迁移

#### ⚠ 三条致命红线（先读再动手）

1. **迁移编号必须严格大于现有最高号**。先 `ls` 确认（当前最高 `0129`，下一号 `0130`）。golang-migrate 对"跳号/低号"会**直接跳过不执行**；同号同方向出现两次会在 iofs 解析阶段（连库前）报 `duplicate migration file`，**整个安装向导起不来**，且一旦编进二进制必须重打包才能修。
2. **up/down 必须成对**，命名严格 `NNNN_name.up.sql` / `NNNN_name.down.sql`（4 位零填充）。`migrate_test.go` 在编译期校验成对 + 撞号。
3. **`server/release/source/...` 是 `deploy.ps1` 从活动 `server/internal` 重新生成的产物**，不是构建源。**只改活动目录 `server/internal/infra/db/migrations/`，绝不手动双写 `release/source`。**

#### 步骤：新增一张业务表

```bash
# 活动目录(注意是 internal,不是 release/source)
cd E:/yxj_geo/geo_system/server/internal/infra/db/migrations
ls | tail -3        # 确认最高号 → 0129,故新号 0130
```

`0130_foo_table.up.sql`：

```sql
CREATE TABLE IF NOT EXISTS foo_records (
  id          BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  tenant_id   BIGINT UNSIGNED NOT NULL,           -- ⚠ 业务表铁律:除 organizations 外都带 tenant_id
  seq_no      BIGINT UNSIGNED NOT NULL DEFAULT 0,  -- 每租户展示序号(见 15.7)
  name        VARCHAR(191) NOT NULL,
  deleted_at  TIMESTAMP NULL DEFAULT NULL,          -- 软删
  created_at  TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  updated_at  TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
  PRIMARY KEY (id),
  KEY idx_tenant (tenant_id),
  KEY idx_tenant_seq (tenant_id, seq_no),          -- seq_no 用非唯一索引(容忍极端重号,不让插入失败)
  UNIQUE KEY uk_name_alive (tenant_id, name, deleted_at)  -- 活跃唯一(软删后可复用同名)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;
```

`0130_foo_table.down.sql`：

```sql
DROP TABLE IF EXISTS foo_records;
```

#### 新增字段 / 回填注意

- `ADD COLUMN ... NOT NULL` **必须给 `DEFAULT`**，否则存量行报错。**MySQL 5.7 的 `TEXT`/`MEDIUMTEXT` 列不支持 `DEFAULT` 字面量**（参考 `platform_accounts.cookies_cipher` 写 `NOT NULL` 由应用层填空串）。
- 纯回填迁移用裸 SQL 时**必须显式 `WHERE deleted_at IS NULL`**（绕过了 GORM 软删）；seq_no 类回填一律带 `WHERE tenant_id > 0`（防 `@tid:=0` 假值致 `CASE` 返回 NULL 违反 `NOT NULL`）。MySQL 5.7 用"同语句读写用户变量 + ORDER BY"写法（8.0 已废弃，本库锁 5.7）。
- 加密列命名 `*_cipher`（见 15.6）。

#### 验收/自测要点

```bash
cd E:/yxj_geo/geo_system/server
go test ./internal/infra/db       # migrate_test 校验成对/撞号/断号
go build ./cmd/geo-server && ./geo-server   # 启动即 AutoMigrate 自动建表
```

- 重启进程，确认表已建、`schema_migrations` 版本到 `0130`。
- `down` 必须可逆或显式 no-op；测一遍回退不报错。

> **二开提示**：`geoctl` 的 `migrate up/down/status/force` 子命令在 `migrate.go` 里**已实现但 cmd 未接线**——出现 dirty 态目前只能直接调库或临时接线 `Force`，没有现成 CLI。`DisableForeignKeyConstraintWhenMigrating=true`，gorm 不建外键，表间完整性全靠应用层，迁移里别依赖 FK 级联。

---

### 15.4 配方四：新增一个前端页面与接口

三套 SPA 工程约定一致（`src/{api,stores,router,layouts,views,components}`），但**菜单数据源不同**：admin/agent 抽到 `src/config/menu.ts` 单一数据源；portal 把菜单**内联**在 `MainLayout.vue` 的 `computed menuItems` 里。

#### portal-web 新增页面（以"我的 Foo"为例）

1. **建 view**：`src/views/FooView.vue`。
2. **路由**（`src/router/index.ts`）—— ⚠ **必须顶部同步 `import`，切勿 lazy/dynamic import**：

```ts
import FooView from '../views/FooView.vue'   // 同步 import
// MainLayout 的 children 里:
{ path: 'foo', name: 'foo', component: FooView, meta: { title: '我的 Foo' } }
```

3. **API 模块**（`src/api/foo.ts`，路径写全）：

```ts
import http from './client'
export const fooApi = {
  summary: () => http.get('/api/v1/portal/foo/summary'),
}
```

4. **菜单**：在 `MainLayout.vue` 的 `computed menuItems` 对应分组 children 加 `{ key:'/foo', label:'我的 Foo', route:'/foo' }`，并补 `parentMap` 高亮映射（portal 是内联菜单，两处都要维护）。

#### admin-web / agent-web 新增页面

view + 路由同上，但菜单改 `src/config/menu.ts`（`key` 必须等于路由 `name`，侧栏/⌘K/面包屑/标题自动派生）：

```ts
// admin-web src/config/menu.ts,某 group.items 里:
{ key: 'foo', label: '我的 Foo', icon: markRaw(AppstoreOutlined) }
// 若区分中心/节点:加 centralOnly:true 或 nodeOnly:true,
// 并同步 stores/server.ts 的 CENTRAL_ONLY_KEYS / NODE_ONLY_KEYS(两处必须一致!)
```

#### 受 tenant 开关控制的页面（portal）

在 `src/api/auth.ts` 的 `TenantInfo` 加字段（后端 `/portal/me` 下发），`MainLayout` 用 `authStore.tenant?.foo_enabled===1` 条件拼菜单，页面 `onMounted` 做空态兜底。

#### 验收/自测要点

- 升级不死循环：本项目强制同步 import + `inlineDynamicImports` 单 bundle，**绝不能用 lazy import**（旧 `index.html` 引用旧 hash chunk 会 404 → reload → 又拿旧 chunk → 死循环）。
- admin 节点裁剪一致性：菜单隐藏的页面，直达 URL 也被 `router.beforeEach` 用 `CENTRAL_ONLY_KEYS/NODE_ONLY_KEYS` 拦回 dashboard。
- ⚠ **菜单/页面门禁只是 UX 层，绝非安全边界**——隐藏后用户仍可直达 URL，权威在后端 Gate（`StorefrontGate`/`CertVerifiedGate`/`if !isNode`）。
- 品牌名严禁硬编码平台真名，解析失败回落 `NEUTRAL_FALLBACK_NAME` 中性词（白标铁律）。

---

### 15.5 配方五：新增一个自媒体发布平台

子系统三层：`platform`（接口+注册表+browserkit 原语）→ 每平台一个 Go 子包 → `selfmedia` 编排域。设计上**刻意每平台一份手写 Go 代码**（通用 DSL 啃不动复杂编辑器，已下线）。完整方法论见 `docs/selfmedia-browser-publisher-playbook.md`。

#### 步骤

**(0) 探真站**：先写交互式登录 smoke（env gated）拿真账号 cookie 存 `%TEMP%/<platform>-cookie.json`；再写 explore 探针 dump 出标题框/正文编辑器（iframe？什么富文本框架）/封面控件/`input[type=file]`/发布按钮 selector。**一切以真站为准，DOM 会漂移**。

**(1) 建子包**：`server/internal/domain/platform/<code>/publisher.go`，实现 `platform.Publisher` 接口 6 方法，并在 `init()` 自注册（百家号样板）：

```go
package myplat

const Code = "myplat"

func init() {
    platform.Register(Code, func(deps platform.Deps) (platform.Publisher, error) {
        return New(deps), nil
    })
}

func (p *Publisher) Code() string { return Code }
func (p *Publisher) Name() string { return "我的平台" }
func (p *Publisher) Login(...) error { return platform.ErrUnsupported } // 无自动登录则返此
func (p *Publisher) CheckHealth(...) (platform.HealthReport, error) { ... }
func (p *Publisher) Publish(ctx, page, art, opts) (platform.PublishResult, error) {
    return p.Run(...) // 把核心拆成可测的 Run:导航→ApplyCookies→fillTitle→uploadCover→fillBody→clickPublishAndExtract
}
func (p *Publisher) FetchStats(...) { ... } // 多数未实现
```

**(2) 写发文逻辑（复用 browserkit）**：
- 正文必须 `browserkit.RenderMarkdownToHTML` 渲染（杜绝 `##`/`**`/`![` 字面进富文本编辑器）；**唯一例外是博客园**——它是原生 markdown 编辑器，保持 md 原文直填，绝不转 HTML。
- 每个 `<img>` 上传平台图床换 CDN URL 原位替换（传不上的整张删，不留外链）。封面/插图走隐藏 file input 的 `browserkit.SetFilesOnInput`（CDP `DOM.setFileInputFiles`，浏览器只吃本地磁盘文件）。
- 判上传完成用 `browserkit.WaitImagePreview` **轮询，绝不固定 sleep**。
- 灌入方式按编辑器类型分（CKEditor=`setData`；Draft.js/Kalamu=真键盘或合成 paste；Quill=`dangerouslyPasteHTML`；ProseMirror/百家号 UEditor=合成 `ClipboardEvent('paste')` text/html）。

**(3) 错误归类**：所有内部错误 `errors.Is` 归到 8 个统一错误码之一（`ErrLoginRequired`/`ErrCaptcha`/`ErrRateLimit`/`ErrContentRejected`/`ErrAccountBanned`/`ErrPlatformDown`/`ErrUnsupported`/`ErrUnknown`），Service 层据此分流（login→重登、captcha→人工、rate_limit→退避、content_rejected→不重试…）。⚠ **遇验证码绝不模拟拖拽滑块**——字符码走 `captchaocr` OCR，其余一律 `ErrCaptcha` 回落人工。

**(4) 注册到 Spec 表**（`selfmedia/spec.go` 的 `specs` 切片加一项）：

```go
{
    Code: "myplat", Name: "我的平台",
    LoginURL: "https://.../login", HomeURL: "https://.../home",
    AuthCookieNames:     []string{"SESSIONID"}, // ⚠ 只放「登录后才出现」的 cookie,访客态设备 cookie 绝不能进
    RequiredCookieNames: []string{"SESSIONID"}, // 落库门槛
    TitleMin: 4, TitleMax: 30, ContentMin: 50, CoverRequired: false,
    Enabled: false,  // ⚠ 真站校准通过前保持 false,不对企业开放
},
```

**(5) 接线**（`selfmedia/platforms_import.go` 加一行空导入，否则 `init()` 不执行、平台休眠）：

```go
_ "github.com/yuanxujie/geo-system/internal/domain/platform/myplat"
```

**(6) 真站验证**后才把 `spec.Enabled` 改 `true`。

#### 验收/自测要点（测试三件套，每平台必做）

- **假编辑器集成测试**：`httptest` 起选择器与真站一致的假 DOM + 真 Chrome 驱动 `Run`，hermetic CI 可跑（断言编辑器内 `##`/`**`/`![` 计数=0 且 `h2`/`strong`/`img`>0）。
- **真账号 smoke**（env gated，默认 dry-run 到发布前停，`<PLAT>_REAL_PUBLISH=1` 才真发）。
- ⚠ **真站契约只能在真站验证，禁止"自己写假站自测当交付"**——假站仅作我方逻辑回归护栏，须如实标注"未在真站验证"。

> **二开提示/坑**：①`per_tenant_concurrency` 必须保持 1（去重与同篇幂等依赖同租户严格串行，调 >=2 会重现"选 5 发 30");②建 tab 绝不能用 browser 级 `Timeout()+CancelTimeout()` 包 `Page()`（会级联杀 page 事件系统），用 `createTabBounded`;③`webp` 图必须转 `jpg` 落盘（部分编辑器校验后缀静默丢图);④复用 `publish_records`/`platform_accounts` 表，不另起表。

---

### 15.6 配方六：接入一个新的 LLM provider

LLM 调用统一经 `domain/llm.Service`。中心模式本地按优先级选 `api_providers`（AES-256-GCM 加密 key，平台公共池 `tenant_id=0`）；节点模式经 `CentralProxy` 代理到中心履约，**key 绝不下发节点**。

#### 情形 A：接 OpenAI 兼容的新模型（无需改代码）

直接在 `api_providers` 加一条记录即可（`Driver=openai` 兼容）。⚠ **`kind` 列是 `NOT NULL` 且无默认值，INSERT 必须显式给 `kind='llm'`**（迁移 `0001_initial_schema` 定义 `kind VARCHAR(20) NOT NULL`，取值 llm/embedding/vision/image）；不仅省略会直接报错，连写空串也永远选不中——`SelectActive/SelectByID/SelectMultimodalLLM` 全部带 `kind = ?`（`KindLLM`）过滤：

```sql
INSERT INTO api_providers (tenant_id, name, driver, kind, base_url, api_key_cipher,
                           model, priority, multimodal, enabled, created_at, updated_at)
VALUES (0, '某厂大模型', 'openai', 'llm', 'https://api.xxx.com/v1',
        /* AES-GCM 密文,经 apiprovider.Service 加密写入,勿直接塞明文 */ ?,
        'xxx-chat', 10, 0, 1, NOW(), NOW());
```

   - ⚠ **`tenant_id` 必须为 0**：2026 起 LLM/图片池统一平台维护，`SelectActive/SelectByID/SelectMultimodalLLM` 都只在 `tenant_id=0` 公共池按 `priority ASC, id ASC` 选最优。
   - 需要被"图片标注/智能选图"选中的多模态模型置 `multimodal=1`（多模态模型同样是 `kind='llm'`，只是 `multimodal=1`；`pickProvider` 在 `Multimodal=true` 时**只选多模态，无则报错绝不回落文本模型**）。
   - key 走 `apiprovider.Service` 的 AES-256-GCM 加密存 `api_key_cipher`，不要手写明文。

#### 情形 B：接非 OpenAI 协议的新 driver（如 anthropic）

需扩 `server/internal/infra/llm` 适配器，新增一个 driver 分支，保持 `domain/llm.Service` 调用契约（`Stream`/`Completion`）不变。`pickProvider` 选择逻辑无需动。

#### 验收/自测要点

- 中心：新 provider 能被 `SelectActive` 选中，删除/禁用后能静默回落默认池（不报错）。
- 节点：节点上配 key 应被拒（节点禁本地配 key）；节点生成走 `CentralProxy.StreamRaw/Completion` 经 fed 打中心，且 serve-time 按 `(BillAction, BillRefID)` 幂等扣代理算力。
- 流式：`llm.Stream` 有 15s SSE 心跳 + 240s 单流超时 + partial 降级，验证长输出不被 60s 网关掐断。

> **二开提示**：密文模板（`ContentEncrypted=1`）只能经 central 解密——节点既拉密文又配本地 provider 且 central 未注入会把密文当明文喂 LLM，`buildMessages` 已显式报错降级。新增 prompt 必须随租户真实业务自适应，**严禁写死行业/客户/示例词**，品牌名从 `org.Name` 变量化。

---

### 15.7 配方七：新增一个可计费动作（种子价 + 扣退成对）

⚠ **铁律：新增任何"可计费动作"必须先配种子价，否则等于白送；扣费与退费必须成对实现。** 当前 action 有 `article`/`image`/`image_annotate`/`metric` 四类并列（`image_annotate` 是独立可计费动作的范例，曾因"借 image 动作"导致桶重号漏分账，故根治为独立桶）。

以新增动作 `video`（视频生成）为例：

#### 步骤

**(1) 常量**：
- `pricing/models.go` 加 `ActionVideo` + 分账事件 `EventCreditVideo`。
- `credit/models.go` 加 `BizConsumeVideo`。

**(2) 映射**：`pricing.creditConsumeEvent` / `creditConsumeBiz` 的 switch 加 `video` 分支。

**(3) 种子价迁移**（下一号 `0130`，遵循 15.3 红线），种全局算力档 `credit_pricing`：

```sql
-- 0130_video_pricing.up.sql  (action × level × scope_id)
INSERT INTO credit_pricing (action, level, scope_id, credits, created_at, updated_at) VALUES
 ('video', 'cost',   0, 30, NOW(), NOW()),   -- 平台成本
 ('video', 'agent',  0, 50, NOW(), NOW()),   -- 代理进货  ⚠ 须 cost ≤ agent ≤ direct
 ('video', 'direct', 0, 80, NOW(), NOW());   -- 直客售价
-- 可选:agent_customer 默认对客户档(须 ≥ agent)
```

**(4) 默认档**：`SeedAgentDefaults` 的 `defaultAgentCustomerCredit` 加 `video` 默认对客户档；`AgentMarkup`/`AgentCustomerPricing` 的 action 遍历列表加入 `video`。

**(5) 扣费**：调 `pricing.ResolveCreditConsume` 解析客户应付 + 分账 → `ChargeCreditConsume(Tx)` 同事务 `credit.DeductTx` + `settleTx`（写 `revenue_shares` 三方分账 + 代理利润入 `wallet`）。**`ref` 必须是生成会话级稳定 id**，且 `NewBillRefID` 返回 0（rand 失败）时调用方必须**中止生成**，绝不退化成无 ref 的免费调用。

**(6) 退费（成对）**：失败/僵尸/panic 路径都要 `RefundByRef("video", id)` 幂等退费。节点动作要在 `RefundByRef` 的 switch 里把 kind 映射到正确的 `node{license}:video` 独占桶（独立动作须独占桶，勿与他动作重号）。

#### ⚠ 退款互斥铁律（最易踩的造钱 bug）

`refundLocalByRef` 第 1 步必须 **`if netCredits>0 退算力 else if netCents>0 退钱包`**——算力类扣费行 `GrossCredits>0` 且 `GrossCents>0`（后者仅账目折算，钱包从未被扣）。**写成两个独立 `if` 会向钱包注入从未扣过的余额 = 凭空造钱。**

#### 验收/自测要点

- 扣费前若无种子价 → 应当报错或显式拒绝（绝不静默白送）。
- 全链路对账：一次消费的 `PlatformCost + SuperProfit + AgentProfit` 之和恒等 gross（三项报表自洽）。
- 幂等：同 `ref` 重复扣费用 `SUM(gross_*)` 净额判断（不能用"存在任一负额行即跳过"，否则 charge→refund→重试charge 会漏退/漏判）。
- 节点形态：消费只从代理预扣池 `NodePrepaidPool` 核销零售价、差价利润结代理钱包，**代理额度全链路只扣一次**（杜绝双扣）；中心失败要 `RefundByRef` 冲销本地。

> **二开提示**：节点跨网络资金操作照 `NodeGrantRecord`/`NodeConvertRecord` 模式建幂等记录（idemKey 唯一 + 三态 saga），中心侧 `ensurePoolRowLockedTx` 行锁须**先于**幂等 Count（避开 REPEATABLE READ 快照陷阱），并在启动期加 Reconcile 续做 pending。

---

### 15.8 跨配方通用红线速查表

| # | 不变量 | 出处配方 |
|---|--------|---------|
| 1 | 迁移号严格 > 现有最高号；up/down 成对；先 `ls` 确认 | 15.3 |
| 2 | `release/source` 是产物，只改活动 `server/internal`，绝不双写 | 15.3 |
| 3 | handler 一律用 `claims.TenantID`，绝不信前端 `tenant_id` | 15.2 |
| 4 | 三角色 + 四端 token(`geo_admin_token`/`geo_portal_token`/`geo_agent_token`)、路由前缀互不串用 | 15.1/15.2 |
| 5 | LLM/媒体 key 绝不下发节点；节点拉底价本地加价、计费回中心 | 15.6/15.7 |
| 6 | 先校验余额闸门后投放；退款幂等且双账本；回执失败退费；批量重投防双扣；`applyPaid` 唯一幂等入账出口 | 15.7 |
| 7 | 新可计费动作必先配种子价；扣退成对；退款算力/钱包互斥 | 15.7 |
| 8 | 敏感字段 AES-256-GCM + AAD 域分隔，master_key 权限 600 不下发节点 | 15.3/15.6 |
| 9 | 新业务表挂 seq_no 钩子（`tenant_seq_counters` 原子分配） | 15.3 |
| 10 | 每平台独立 Go 包，实现 `Publisher` + registry 注册 + `platforms_import` 引入；真站验证，禁假站自测当交付 | 15.5 |
| 11 | 三套 SPA `go:embed` 进 binary；节点靠 `isNode` 裁剪，菜单 `centralOnly/nodeOnly` 与后端 KEYS 同步 | 15.4 |
| 12 | 不写硬编码 mock；仪表盘走真实聚合；品牌变量化；AI prompt 零行业硬编码 | 15.4/15.6 |

#### 给 seq_no 钩子补完整（配合红线 9）

新业务表建好后（已在迁移加 `seq_no` 列 + `idx_tenant_seq`），在 `seqno.go` 的 `AllEntities` 加 `EntityFoo = "foo_records"`（**entity 串恒等于表名**），并在 model 实现 `BeforeCreate`：

```go
func (m *FooRecord) BeforeCreate(tx *gorm.DB) error {
    return seqno.Assign(tx, &m.SeqNo, m.TenantID, seqno.EntityFooRecords)
}
```

`seqno.Assign` 仅在 `*cur==0 且 tenantID>0` 时分配（系统级 `tenant_id<=0` 静默跳过，seq_no 留 0 前端显示"—"）；分配靠 `INSERT...ON DUPLICATE KEY UPDATE seq=LAST_INSERT_ID(seq+1)` 行锁串行化保不重号。⚠ seq_no 是**装饰字段**，业务/外键/API/路由一律用全局 `id`。

---

## 16. 必须遵守的不变量与避坑清单

本章把全项目历经生产事故沉淀的**硬性不变量**集中成册。每条都给出「为什么(踩过什么坑)」和「怎么做(可操作的规则)」。二次开发时请把本章当作 code review 的检查表逐条核对——这些不是风格建议,而是**违反即出资金/数据/上线事故**的铁律。

> 阅读约定:本章引用的文件路径以活动目录 `server/internal/...` 为准;具体函数/字段名以代码为准。涉及的细节在前面各章已展开,本章只做"不变量"层面的收口。

---

### 16.1 总览速查表

| # | 不变量 | 违反后果 | 关键落点 |
|---|--------|----------|----------|
| 1 | 迁移号严格 > 现有最高号,up/down 成对 | 撞号→安装向导整体起不来;低号被永久跳过不执行 | `server/internal/infra/db/migrations` |
| 2 | `release/source` 是产物不是源,只改活动 `server/` | 双写漂移、孤儿迁移撞号、改动被覆盖 | `deploy.ps1` 重生成 |
| 3 | 业务表带 `tenant_id`,handler 用 JWT claims 收口 | 越权读写他人数据 | `tenant_gate.go` + handler |
| 4 | 三角色 + 四端独立 token/前缀,互不串用 | 跨域 token 互通、权限绕过 | `app.go` 路由组 |
| 5 | 密钥/底价不下发节点,计费回中心结算 | 密钥泄露、白嫖中心算力 | `node` 联邦 |
| 6 | 计费五条(先闸门后投/退款幂等双账本/回执失败退费/批量防双扣/applyPaid 唯一出口) | 凭空造钱、免费孤儿单、漏退 | `pricing`/`payment`/`meiti` |
| 7 | 新可计费动作必先配种子价,扣退成对 | 等于白送 | `credit_pricing` 种子 |
| 8 | 敏感字段 AES-256-GCM + AAD,master_key 600 不下发 | 密文可被跨域解、节点拿到明文 | `cipher` + `config.yaml` |
| 9 | 新业务表挂 `seq_no` 钩子 | 企业看到全局 id 而非本企业序号 | `seqno.go` + BeforeCreate |
| 10 | 自媒体发布器:每平台独立包 + 注册 + 真站验证 | 假站自测无可信度、平台休眠 | `platform`/`selfmedia` |
| 11 | 三套 SPA go:embed,节点靠 isNode 裁剪,菜单 KEYS 同步 | 节点误调中心专属端点 404 | 前端 + 后端 KEYS |
| 12 | 无硬编码 mock、品牌变量化、prompt 零行业硬编码 | 白标穿帮、AI 内容跑偏 | 仪表盘/品牌/prompt |

---

### 16.2 数据库迁移(不变量 1、2)

#### 16.2.1 迁移号必须严格大于现有最高号

**为什么**:迁移引擎是 golang-migrate,source 走 `iofs`(从 `embed.FS` 读)。

- **撞号是致命事故**:同一 `version` 出现两次,golang-migrate 在 `iofs` 解析阶段(**连库之前**)就报 `duplicate migration file`,导致安装向导整体起不来。真实事故:`0062` 撞号致安装向导无法启动。一旦编进二进制,必须重打包才能修。
- **低号会被永久跳过**:golang-migrate 只执行比当前版本更高的迁移。误用一个已被跳过的低号,该迁移**永远不会执行**。
- **断号不致命但要警惕**:本项目约定连续递增,实测存在 `0081` 缺失(`0080→0082`)。`migrate_test.go` 仅 `t.Logf` 告警不 fail。

**怎么做**:

```bash
# 第一步永远是:先看活动目录当前最高号,绝不凭记忆假设
ls server/internal/infra/db/migrations | tail
# 新号 = 最高号 + 1,4 位零填充,例如当前最高 0129 → 新建 0130
```

1. 必须**成对**建 `NNNN_name.up.sql` + `NNNN_name.down.sql`,命名匹配 `^(\d+)_.+\.(up|down)\.sql$`。
2. `down` 必须可逆或显式 no-op(纯回填类参考 `0125`,纯数据修复参考 `0100`)。
3. 建完跑 `go test ./internal/infra/db`,`migrate_test.go` 在编译期守护撞号/缺对/断号。
4. 启动时 `app.New` 无条件调 `db.AutoMigrate`(`m.Up()` 跑到最新,`ErrNoChange` 忽略),新迁移随新二进制部署即自动生效,**无需手动执行**。

**建表/建字段规范**(遵循 `0001_initial_schema.up.sql`):

| 约束 | 规则 |
|------|------|
| 主键 | `id BIGINT UNSIGNED AUTO_INCREMENT` |
| 引擎/字符集 | `ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci` |
| 多租户 | 业务表带 `tenant_id BIGINT UNSIGNED` + `idx_tenant_*` 打头索引 |
| 软删 | `deleted_at TIMESTAMP NULL` + 复合 UK 含 `deleted_at`(如 `uk_name_alive(name,deleted_at)`) |
| 加密列 | 命名 `*_cipher` |
| 新字段 NOT NULL | **必须给 DEFAULT**(否则存量行报错);但 MySQL 5.7 的 `TEXT/MEDIUMTEXT` **不支持 DEFAULT 字面量**(如 `cookies_cipher`),需 `NOT NULL` 由应用层写空串 |

> **5.7 兼容红线**:本库锁 MySQL 5.7。回填用「同语句内读写用户变量 + ORDER BY」写法(参考 `0090`,8.0 已废弃);`JSON` 列需 5.7.8+;dsn 必须带 `multiStatements=true`(迁移多语句依赖)与显式 collation(防 1366 中文报错)。

> **软删复合 UK 是哑约束**:`uk_xxx_alive(field,deleted_at)` 对活跃行(`deleted_at=NULL`)在 MySQL 实际**不去重**(NULL 不参与唯一判定),即同名活跃账号可重复,**必须在应用层 Create 预检兜底**。

#### 16.2.2 release/source 是产物,不是构建源

**为什么**:`server/release/source/...` 是 `deploy.ps1` 从活动 `server/internal` **重新生成的打包输入产物**,repo 里那份可能是陈旧快照。tar 覆盖式升级不删旧文件→残留**孤儿迁移撞号**(与 dist bundle 体积膨胀同根)。

**怎么做**:

- 改 Go/SQL **只改活动目录** `server/internal`,绝不手动双写 `release/source`。
- 打包前 `release.go` 调 `db.ValidateSourceMigrations` 做撞号 fail-fast + `pruneStaleEmbedAssets` 按 `.distfiles` 清陈旧产物。
- 节点发布包现编现打:`go build` 通过 `go:embed` 把迁移打进节点二进制。

> 注意:`geoctl` 的 `migrate up/down/status/force` 子命令目前**只在注释里规划、尚未注册**。dirty 态/手动回退暂无现成 CLI 入口,需直接调库(`migrate.go` 的 `Down/Force/Status` 已实现但未接线)。

---

### 16.3 多租户与鉴权(不变量 3、4)

#### 16.3.1 tenant_id 强制收口

**为什么**:除 `organizations` 外所有业务表带 `tenant_id`(`0`=平台级,`>0`=企业级,部分表如 `knowledge_items` 不允许 0)。前端传入的租户标识**绝不可信**。

**怎么做——双层收口**:

1. **中间件层** `tenant_gate.go`:portal/agent 路由组在 `Auth` 之后校验 `claims.TenantID>0`、租户存在、`org_type` 与入口匹配、`status=1`、未 `migrated`、未过期。`super_admin`(tenant_id=0)**不经此门**,走 `/admin`。
2. **handler 层**:业务查询一律用 `MustClaims` 取 `claims.TenantID` 做 `WHERE` 收口;代理端再叠加 `parent_agent_id == cl.TenantID`(越权护栏);节点联邦端点用 `NodeAgentTenantID(c)`(由 license 解析,节点无法伪造)收口。

> **坑**:给 `super_admin` 加的端点别误挂到 portal/agent 组,否则 `TenantGate` 因 `TenantID<=0` 直接 403 `no_tenant`。

#### 16.3.2 四端 token / cookie / 路由前缀互不串用

**为什么**:四个前端入口各用独立 cookie 名与路由前缀,复用 cookie 名会导致跨域 token 互通、权限绕过。

| 端 | Cookie 名 | 路由前缀 | 允许角色 | 备注 |
|----|-----------|----------|----------|------|
| admin | `geo_admin_token` | `/api/v1/admin/*` | `super_admin` | TTL 更短 |
| portal | `geo_portal_token` | `/api/v1/portal/*` | `org_admin`/`org_user` | TenantGate=enterprise |
| agent | `geo_agent_token` | `/api/v1/agent/*` | `agent_admin`/`agent_user` | 节点上一律 404 |
| node | 无 cookie,`X-Node-License` 头 | `/api/v1/node/*` | 联邦 | NodeRateLimit 限流 |

- JWT 单 HS256(claim `uid/tid/role` + 可选 `imp`),`WithValidMethods` 防 alg 混淆。
- `extractToken` 优先 cookie 再回落 `Authorization: Bearer`。
- Logout 写 Redis 黑名单(登出立即失效);Redis 故障时黑名单/限流多 fail-open 放行,但**安全关键路径**(`RedeemImpersonate`)Rdb 为 nil 直接 503 不放行。
- **impersonate 不新增角色**:代入沿用被代入身份的角色跑业务,只在 claim 加 `imp`;`ticket` 兑换必须 `GetDel` 原子一次性 + 校验 `agentID==NodeAgentTenantID(c)`(否则跨节点重放越权)。

---

### 16.4 中心-节点-代理联邦(不变量 5)

**为什么**:中心(平台)托管全部数据与供应商密钥;节点是某代理的私有化二进制,经 `X-Node-License` 联邦回中心。密钥一旦下发节点即不可控。

**铁律**:

| 规则 | 落点 |
|------|------|
| LLM/媒体密钥**绝不下发节点** | 节点 `FedClient` 带 license 回中心,中心用中心 key 履约,结果回节点 |
| 底价实时拉中心,节点只做**本地加价** | `FetchPricing`;拉取失败一律 **fail-closed** 当未授权 |
| 一切计费**回中心结算** | `refType=node{licenseID}:{action}` 各动作独立命名空间防撞桶 |
| 中心地址/运行形态**编译期 ldflags 固化** | `compiledCentralAPI`/`compiledMode`,节点 config 不可翻转 |
| 中心签的 JWT 在节点**不被信任** | 节点用自己的 secret 本地签会话 |
| license 明文**只返回一次** | 库里只存 SHA256 哈希 |

> **节点退款是双账本**(见 16.5):`RefundByRef = refundLocalByRef + fed.Refund`,本地客户 + 中心代理各冲销一次,两者各幂等。曾有"只退中心丢本地"的钱漏。

---

### 16.5 计费/资金(不变量 6、7)—— 最高优先级

资金代码是事故重灾区。以下每条都对应过真实漏洞。

#### 16.5.1 五条核心不变量

1. **先校验余额闸门、后投放**。媒体投放必须先 `EnsureMediaBalance` 再建单,堵节点遗留的「先建单后扣费」免费孤儿单。`ApproveOrder/RejectOrder` 用 `HasActiveCharge` 校验有效扣费(净额>0)+ CAS 抢占 `review_status`,否则零扣费免费发稿。
2. **退款幂等且双账本**。节点本地客户 + 中心代理各冲销一次,按同一 `(refType,refID)` 幂等。
3. **外部回执失败要退费**,但**先投后退禁忌**:外发响应不确定(传输级/5xx/解析失败)绝不立即退款,走 `markExternalUncertain` 保扣待对账;**只有明确业务拒单**(errorCode 非空)才退。`applyExternalStatus` 有终态单调守卫 + 守恒守卫(已退款订单收到「已发布」回执不静默翻成功)。
4. **批量重投防双扣**。`processOne` 必须先原子认领 `pending→placing`,崩溃停在 `placing` 不被 `ReconcileOnce`(只捞 pending)重投;`len(res.Created)==0` 时绝不标 `Placed`。
5. **applyPaid 是唯一幂等入账出口**。回调 + 主动查单双保险共用 `applyPaid`(条件 `UPDATE` `RowsAffected==1`,`pending|expired→paid`)。绝不另写入账逻辑。

#### 16.5.2 退款互斥铁律(凭空造钱的根)

```
// refundLocalByRef 第 1 步必须互斥,绝不写成两个独立 if:
if netCredits > 0 {
    退算力
} else if netCents > 0 {
    退钱包
}
```

**为什么**:算力类扣费行同时有 `GrossCredits>0` 且 `GrossCents>0`(后者仅账目折算,钱包从未被扣)。写成两个独立 `if` 会向钱包注入从未扣过的余额 = **凭空造钱**。

#### 16.5.3 新增可计费动作的完整清单(不变量 7)

> 铁律:**新动作必有种子价否则白送;扣费与退费必须成对**。漏配种子价 = 平台白送成本。`image_annotate` 重构成独立动作即因旧实现借 `image` 动作致桶号重号被幂等吞漏分账。

1. `pricing/models.go` 加 `ActionXxx` + `EventCreditXxx` 分账事件常量。
2. `credit/models.go` 加 `BizConsumeXxx`。
3. `pricing.creditConsumeEvent/creditConsumeBiz` 加 switch 分支映射。
4. 写迁移**种子全局算力档** `credit_pricing`(cost/agent/direct 三档 + 可选 agent_customer)。
5. `SeedAgentDefaults` 的 `defaultAgentCustomerCredit` 加默认对客户档。
6. `AgentMarkup`/`AgentCustomerPricing` 的 action 遍历列表加入新动作。
7. 退款:在 `RefundByRef` 的 switch 里把 kind 映射到正确的 `node{license}:xxx` 独立桶。
8. 节点联邦动作须在 `isBillableAction` 白名单(防未知 action 骗 0 价)。

#### 16.5.4 其它资金避坑

| 坑 | 规则 |
|----|------|
| 幂等净额口径 | 用 `SUM(gross_*)` 净额判断,**不能**用「存在任一负额行即跳过」,否则 charge→refund→重试 charge 会漏退/漏判 |
| 节点预扣池行锁顺序 | `ensurePoolRowLockedTx`(FOR UPDATE)**必须先于**幂等 Count(REPEATABLE READ 快照陷阱);首充无池行先 OnConflict-DoNothing 建零行再锁 |
| 微信支付 | `time_expire` 必须北京时区 `+08:00`(UTC 宿主输出 `Z` 会被微信拒单);`code_url` 绝不 encode;`api_v3_key` 须恰 32 字节 |
| expired 态 | 是纯 UI/对账态零资金风险,绝不在 `maybeExpire` 关上游单;查单窗口须纳入 expired,否则回调丢失永不入账 |
| 媒体回调验签 | 空 `sign` 一律拒绝(不留免验签后门);比较 `app_key` 前双方 `TrimSpace` |
| 图片标注并发 | 必须用 `ClaimForFirstAnnotation` 的 DB 条件 `UPDATE RowsAffected==1` 作唯一计费凭证,内存快照在并发下会各扣一次 |
| `NewBillRefID` rand 失败返 0 | 调用方必须**中止生成**,绝不退化成无 ref 的免费调用 |
| 赦免前置不变量 | `AmnestySeedPool` 必须在任何新模型充值/兑换之前(`HasNodePrepaidActivity` 为假),否则池翻倍平台兜底 |

---

### 16.6 加密(不变量 8)

**为什么**:`api_key`、提示词正文等敏感字段如果明文落库或跨域可解,泄露即灾难。

**怎么做**:

- 用 **AES-256-GCM**,`master_key` 在 `config.yaml`(权限 **600**),`master_key` **不下发节点**。
- 必须带 **AAD 做域分隔**(如 `"prompt-template"`),防止 A 域的密文被 B 域解密器解开(实测 `applyEncTemplate` 解不开 `api_key` 密文即靠此)。
- 二阶段提示词加密:中心加密下发(节点解不开),生成时密文回中心解密插值。
- 加密列命名 `*_cipher`;`TEXT/MEDIUMTEXT` 类密文列由应用层写空串(5.7 不支持 DEFAULT)。

---

### 16.7 每租户序号 seq_no(不变量 9)

**为什么**:业务主键 `id` 全局自增,企业列表看到的不是"本企业第几条"。`0090` 引入 `seq_no` 展示序号。

**怎么做**:新增业务表必须:

1. `seqno.go` 加 `EntityXxx` 常量(**值恒等于表名**)并加入 `AllEntities`(供 node 数据迁移回种)。
2. 迁移给表加 `seq_no` 列 + **非唯一** `idx_tenant_seq(tenant_id,seq_no)`。
3. model 实现 `BeforeCreate(tx)` 调 `seqno.Assign(tx, &m.SeqNo, m.TenantID, seqno.EntityXxx)`。

分配靠 `INSERT ... ON DUPLICATE KEY UPDATE seq=LAST_INSERT_ID(seq+1)`,命中行排它锁串行化保不重号。

> **坑**:`seq_no` 是**装饰字段**——用非唯一索引(node 批量复制不带 seq_no 不会撞键),业务/外键/API/路由一律用全局 `id`;`tenant_id<=0` 时 `Assign` 静默跳过(系统模板 seq_no 留 0,前端显示「—」)。回填一律带 `WHERE tenant_id>0`(防 `@tid:=0` 假值致 CASE 返回 NULL 违反 NOT NULL)。

---

### 16.8 自媒体发布器(不变量 10)

**为什么**:每个平台编辑器奇葩(ProseMirror/Draft.js/Quill/CKEditor/UEditor/Kalamu/原生 markdown),通用 DSL 啃不动已下线,改回"每平台一份 Go 代码"。**真站契约只能在真站验证**——用户痛斥"自己写假站自测当交付"是畸形测试无可信度。

**接入新平台必须**(详见 `docs/selfmedia-browser-publisher-playbook.md`):

1. 在 `server/internal/domain/platform/<code>/` 新建独立 Go 包,实现 `platform.Publisher` 全部 6 方法(Code/Name/Login/CheckHealth/Publish/FetchStats)。
2. `init()` 调 `platform.Register(Code, ctor)` 自注册。
3. 在 `selfmedia/platforms_import.go` 加一行 `_ import`(**不加这行注册不执行、平台休眠**)。
4. 在 `selfmedia/spec.go` 加规则项(AuthCookieNames/RequiredCookieNames/Title/Content/Cover 校验);真站校准通过前 `Enabled:false`。
5. 所有内部错误 `errors.Is` 归到 **8 个统一错误码**(`ErrLoginRequired`/`ErrCaptcha`/`ErrRateLimit`/`ErrContentRejected`/`ErrAccountBanned`/`ErrPlatformDown`/`ErrUnsupported`/`ErrUnknown`)。
6. 测试三件套:假编辑器集成测试(hermetic)+ 真账号 smoke(env gated,默认 dry-run)+ explore 探针。**假站仅作我方逻辑回归护栏,须如实标注"未在真站验证"**。

**跨平台命门(踩过的坑)**:

| 坑 | 规则 |
|----|------|
| markdown 字面 | 富文本编辑器**必须** `RenderMarkdownToHTML` 渲染(否则发出字面 `## ** ![`);**博客园例外**(原生 markdown 编辑器,保持原文直填,转 HTML 反污染) |
| 单租户并发 | `per_tenant_concurrency` **必须保持 1**,调 ≥2 会破坏去重/重现"选 5 发 30",除非给 `publish_records` 加唯一约束 |
| 看门狗名额 | `runWorker` 名额**恰好释放一次**(只在外层 select 后释放,内层绝不碰 limiter);时序铁律 `publishTimeout(6min) < workerHardTimeout(8min) < staleRunningAfter(12min)` |
| 建 tab 超时 | **绝不能**用 browser 级 `Timeout()+CancelTimeout()` 包 `Page()`(级联取消连根杀 page 事件系统);用 `createTabBounded` goroutine + select,超时返 `ErrBrowserUnresponsive` 交 `RecreateBrowser` 自愈 |
| AuthCookieNames | 只能放"登录后才出现"的 cookie,访客态设备 cookie(如头条 `ttwid`)进了会误判登录成功存残缺态 |
| 图片本地化 | 浏览器 file input 只吃本地磁盘文件;`webp` 必须转 `jpg`(部分编辑器校验后缀静默丢弃) |
| 抓链接 | 审核中文章列表常无公开直链,取 `preview?...id=` 拼内容页;用标题 hint 定位防抓到旧文章 |
| 验证码 | 字符码走 `captchaocr`(须 `CGO_ENABLED=1`);滑块/极验等**一律 `ErrCaptcha` 人工,绝不模拟拖拽**(红线) |

> 本子系统复用 `publish_records` 与 `platform_accounts`,不另起表。

---

### 16.9 前端三套 SPA 与节点裁剪(不变量 11)

**为什么**:三套 SPA 经 `go:embed` 打入 binary;节点端靠 `isNode` 裁剪 UI,菜单与后端路由必须一致,否则节点误调中心专属端点 404。

**怎么做**:

- 菜单 `centralOnly`/`nodeOnly` 标记必须与后端 `server.ts` 的 `KEYS` 同步。
- 节点页 404 多是前端误调中心专属端点;agent-web 是中心专属(节点上路由组一律 404)。
- 节点逐企业开关经 `FedClient.Account` 拉中心权威值,拉取失败 **fail-closed** 当未授权。
- 客户加价在 `agent_customer` 层;node 包不能反向依赖业务包(避免 import 环)。

---

### 16.10 无硬编码 / 品牌变量化 / prompt 零硬编码(不变量 12)

**为什么**:这是白标 SaaS 的命门——一处硬编码即穿帮,且 ChatGPT 在做代码审查,功能可行性与代码规范都被盯着。

**怎么做**:

| 红线 | 规则 |
|------|------|
| 仪表盘 | 走真实聚合,不写硬编码 mock(真假透明面板的"美化/虚构"是产品特性,由超管/代理双控 ratio,且**绝不下发公开报告**,与本红线不冲突) |
| 品牌 | 必须全程变量化(含 AI 测评报告),严禁硬编码「元序界 GEO」等品牌名;出品方品牌按归属 `ResolvePublisher`(代理/平台/中性词) |
| AI prompt | **零行业硬编码**:禁写死行业/客户类型/示例,必须随租户真实业务(企业资料/知识库/线索)自适应 |
| 模型/token | portal-web 任何页面**不得露出** LLM 内部技术细节(模型名/token) |

---

### 16.11 二开提示:把不变量变成可执行的护栏

新功能合入前,按下面顺序自检,能挡住本章大部分事故:

1. **改了迁移?** → `ls migrations` 确认最高号 → 新号严格 +1 → up/down 成对 → `go test ./internal/infra/db`。
2. **改了 Go/SQL?** → 确认只动活动 `server/internal`,没碰 `release/source`。
3. **加了端点?** → handler 用 `claims.TenantID`(或 `NodeAgentTenantID`)收口;代理端叠 `parent_agent_id`;对外发布类挂 `CertVerifiedGate`。
4. **碰了钱?** → 先闸门后投放;扣退成对且按 `(refType,refID)` 幂等;退款互斥;入账只走 `applyPaid`。
5. **新可计费动作?** → 走 16.5.3 八步清单,**先配种子价**。
6. **加了敏感字段?** → AES-256-GCM + AAD,`*_cipher` 命名。
7. **加了业务表?** → 挂 `seq_no` 钩子 + 非唯一索引。
8. **接了新平台?** → 独立包 + `platforms_import.go` 注册 + 真站验证,假站结果如实标注。
9. **改了前端?** → 节点裁剪 `KEYS` 同步;品牌/prompt/仪表盘无硬编码。

> 把这套自检接入 CI(`migrate_test.go` 已守迁移撞号;计费/收口/品牌建议补单元测试或 lint 规则),让不变量从"靠记忆"变成"靠机器拦截"——这是降低事故复发率最划算的二开投资。

---

## 17. 附录：CLI 工具、环境变量与常见问题

本章是给二开团队的"速查手册"：把分散在各子系统里的命令行工具、调试探针、环境变量开关和踩坑经验集中成一处。除非特别说明，文中提到的路径都相对于仓库根 `E:\yxj_geo\geo_system`，可直接 `grep` 验证。

### 17.1 geoctl：随包分发的运维 CLI

`geoctl` 是与主程序 `geo-server` 一同交叉编译、打进每个发布包的轻量运维工具（基于 cobra）。它**永远以 `CGO_ENABLED=0` 编译**（不需要内置 embedding，纯静态更省心），入口在 `server/cmd/geoctl/main.go`。

| 子命令 | 状态 | 用途 |
| --- | --- | --- |
| `geoctl version` | 已实现 | 打印版本信息：`geoctl <version> (tag=.. commit=.. built=..)`，取自 `internal/pkg/version`。与 `geo-server` 同一套 ldflags，可用于核对节点二进制版本是否被正确编入 |
| `geoctl convert-from-node` | 已实现 | 把本机"独立节点"就地升级为"完整独立中心"，保留全部企业/客户数据 |
| `geoctl migrate up/down/status/force` | 规划中（未实现） | 迁移管理，代码注释里标注为"阶段 B" |
| `geoctl reset-password` | 规划中（未实现） | 重置密码，"阶段 D" |
| `geoctl provider list/...` | 规划中（未实现） | LLM provider 管理，"阶段 D" |

> 注意：`main.go` 顶部注释把后四类列为"规划中"，但 `root.AddCommand` 只注册了 `versionCmd()` 与 `convertCmd()` 两条。`migrate`/`reset-password`/`provider` 目前**不可用**，不要照注释直接敲——需以代码为准。

#### geoctl convert-from-node（节点降级为中心）

实现在 `server/cmd/geoctl/convert.go`，配套领域逻辑在 `internal/domain/convert` 包（`convert.go`）——`convert.go` 顶部 import 的是 `github.com/yuanxujie/geo-system/internal/domain/convert`，`ProbeConvert`/`ApplyConvert`/`ValidateMasterKey` 均定义在 `server/internal/domain/convert/convert.go`（**不在** `internal/domain/node` 下，去那里 grep 会找不到）。流程：读 `config.yaml` 的 `master_key` 试解密校验密钥正确 → `ProbeConvert`（要求已安装、库非 dirty）→ `ApplyConvert`（单事务内：跑前向迁移 + 企业 `parent_agent_id` 归 0 转直属 + 删除解不开的系统模板）→ 改写 config（`node`→`central`、清空 `license_key`）。

常用参数：

| Flag | 默认值 | 说明 |
| --- | --- | --- |
| `--config` | `configs/config.yaml` | 指向节点真实 config.yaml（从中读 DSN 与 master_key，免手动粘贴密钥） |
| `--dry-run` | `false` | 只探测并打印将要做的改动，**不写库、不改 config** |
| `--yes` | `false` | 跳过交互确认直接执行 |
| `--port` | 空 | 转换后监听端口（如 `:8200`），留空=保持现有端口 |
| `--force` | `false` | 即便 config 当前不是 node 模式也强制执行（危险，慎用） |

典型操作序列（Linux 节点）：

```bash
./stop.sh                                    # 先停机
# 换上中心版二进制
./geoctl convert-from-node --config configs/config.yaml --dry-run   # 先空跑看改动
./geoctl convert-from-node --config configs/config.yaml --yes       # 确认后执行
./start.sh                                    # 以中心形态启动
```

### 17.2 cmd/ 下的一次性调试/取证工具

`server/cmd/` 下除 `geo-server`（主二进制）和 `geoctl` 外，还有一批一次性诊断工具。**铁律：这些工具发布前必删、绝不进发布包。** 节点发布包（`internal/domain/node/release.go`）只编译 `./cmd/geo-server` 与 `./cmd/geoctl`，天然不含它们；但开发机上务必确认，尤其 `minttoken` 硬编码了 jwt secret。

| 工具 | 文件 | 用途 | 风险/备注 |
| --- | --- | --- | --- |
| `shotdbg` | `cmd/shotdbg/main.go` | AI 测评回复截图的**有头交互式**调试服务：go-rod 开可见窗口 + 本地 HTTP 端点 `/info` `/capture` `/fullpage` `/eval`，profile 持久化登录，用生产同款 prober 定位截图坏因 | 仅本地调试 |
| `shotprobe` | `cmd/shotprobe/main.go` | AI 测评截图独立复现器：导出 cookies JSON → 指定 platform 截图到 png，**不依赖 DB/server**，用于对比改 `seed.go` 截图配置前后 | 仅本地调试 |
| `verifypub` | `cmd/verifypub/main.go` | 真实发布核验：用 master_key 解密平台账号 cookie → 浏览器注入打开 `published_url` 核验在线（标题命中/非登录页/非404）+截图，含 `probe-*` 诊断模式 | 用完即删 |
| `minttoken` | `cmd/minttoken/main.go` | 用 jwt secret 铸 portal token 供本地真站发布联测调 API | **secret 硬编码**，用完即删 |
| `captcha-probe` | `cmd/captcha-probe/main.go` | 验证码救援 PoC：有头 chromium 走 proxy → 手动扫码/拖滑块 → 导出带通行证的 CookieBundle | 投产前最小验证 |

### 17.3 环境变量速查

所有 `GEO_*` 与平台前缀变量均通过 `os.Getenv` 读取，可用 `grep -rhoE 'os\.Getenv\("[A-Z_]+"\)'` 复核。下面按用途分组，只列代码中确有读取的。

#### 运行时/嵌入向量（embedding）

| 变量 | 读取处 | 作用 |
| --- | --- | --- |
| `GEO_ALLOW_LOCAL_EMBED` | `internal/domain/embedding/service.go` | 允许 hash 兜底 embedding（无 provider、无内置后端时）。生产慎开——向量质量差 |
| `GEO_EMBED_CACHE_CAP` | 同上 | embedding LRU 缓存容量 |
| `GEO_EMBED_CACHE_TTL_S` | 同上 | embedding LRU 缓存 TTL（秒） |
| `GEO_EMBED_BACKEND` | `internal/infra/embedder/*` | 选择内置 embedding 后端 |
| `GEO_EMBED_MODEL_URL` | `internal/infra/embedder/assets.go` | ONNX 模型下载地址覆盖 |
| `GEO_ONNXRUNTIME_URL` | `installer.go` / `assets.go` | onnxruntime 运行库下载地址覆盖 |
| `GEO_GH_PROXY_HOST` | `assets.go` | GitHub 下载代理主机（国内拉资产用） |

#### 自定义域名 TLS / 节点升级脚本（由随包脚本写入并读取）

| 变量 | 读取处 | 作用 |
| --- | --- | --- |
| `GEO_CONFIG` / `GEO_API_BASE` / `GEO_WEBROOT` | `customdomain/setup.go`、`node/deploy_assets.go`、`nginx/site_template.go` | 证书 cron / nginx 站点的 config 路径、后端 API 基址、webroot（HTTP-01 验证目录） |
| `GEO_TLS_CRON_TOKEN` | `node/deploy_assets.go` | acme cron 调后端 `/tls-pending` 的鉴权令牌 |
| `GEO_CERT_DIR` | 同上 | 变量证书落盘目录（nginx 握手现读） |
| `GEO_CRON_LOG` | 同上 | 证书 cron 日志路径 |
| `GEO_SVC_UNIT` | `node/templates.go` | 升级脚本里的服务单元名（委托 `systemctl`/`supervisorctl restart`） |
| `GEO_PRIMARY_HOST` | `app/middleware/sitehost.go` | 站点主域名判定 |

#### 自媒体发布器探针（一次性 smoke/explore，env-gated）

每个平台子包都有一组 env-gated 的真站探针测试，命名极有规律。以 `<PLATFORM>` 代指 `BAIJIAHAO`/`TOUTIAO`/`ZHIHU`/`CSDN`/`CNBLOGS`/`JIANSHU`/`SOHU`/`NETEASE`/`BILIBILI`：

| 变量模式 | 作用 |
| --- | --- |
| `<PLATFORM>_COOKIE` | 真账号 cookie（JSON），喂给探针打开真站编辑器 |
| `<PLATFORM>_LOGIN` | 触发交互式登录 smoke（拿 cookie 存 `%TEMP%`） |
| `<PLATFORM>_EXPLORE` | 探针：dump 真站选择器（标题框/编辑器/封面/file input/发布按钮） |
| `<PLATFORM>_SMOKE_HEADLESS` | smoke 是否无头运行 |
| `<PLATFORM>_REAL_PUBLISH` | **真发开关**——不设则 smoke 默认 dry-run 到发布前停止 |
| `<PLATFORM>_PROBE_*` | 各平台专项探针（如 `CSDN_PROBE_PASTE/TAG/CONTENT`、`NETEASE_PROBE_CONTENT`、`TOUTIAO_VERIFY`、`BILIBILI_PROBE_IMG/CAPTCHA`） |
| `GEO_COVER_URL` | 覆盖各 smoke 用的真实封面图 URL（见 baijiahao/zhihu/toutiao/sohu/netease smoke 测试） |
| `GEO_TT_NETLOG` | 头条专用：`1` 看 publish/auto-save 网络诊断、`2` 全 XHR 抓包（排查 7050"保存失败"） |

集成测试还用 `GEO_TEST_MYSQL_DSN`（selfmedia 派发/去重/转投集成测试需真 MySQL）、`GEO_PREVIEW`（metric 导出预览测试）。

> 这些探针变量**只在测试文件里读取**，生产二进制不依赖它们。二开时如需复现真站问题，照 `docs/selfmedia-browser-publisher-playbook.md` 用对应 `<PLATFORM>_EXPLORE`/`_COOKIE` 跑探针，cookie 一般存 `%TEMP%\<platform>-cookie.json` 可无人值守反复取证。

### 17.4 常见问题（FAQ）

#### Q1：装机/升级报 `duplicate migration`（迁移撞号）

**根因**：迁移号必须严格大于真实最高号；`golang-migrate` 的 iofs 加载器遇到重号会在"连库前"直接报 `duplicate migration` 起不来。tar 覆盖式解压**不删旧文件**，开发机 `server/release/source/.../migrations` 里残留的孤儿迁移会随 `//go:embed` 进节点包。

**规避**：
- 新增迁移前先 `ls` 看真实最高号，绝不凭印象假设；
- 打包前由 `internal/infra/db/migrate.go` 的 `ValidateSourceMigrations`（定义在 `migrate.go:28`，由 `release.go` 编译前调用 `db.ValidateSourceMigrations`）fail-fast 查撞号——它**只查撞号、不查断号**（跳号是允许的）；
- 报错时去 `release/source` 清掉孤儿迁移，再用更高的新版本号重打包。

#### Q2：改了 Go 代码但节点构建没生效——`release/source` 是产物不是源

`server/release/source/` 是 `deploy.ps1` 的 `Pack-Source` 步骤**重新生成的快照**（节点最终 `go build` 的源闭包：go.mod/sum + cmd/internal/pkg + 三端 dist + vendor）。它是输出不是输入。改 Go 逻辑只改活动目录 `server/internal|cmd|pkg`，`deploy.ps1` 会重新拷贝；**别手动双写陈旧快照**。

#### Q3：节点一键升级后没自动重启（宝塔/supervisord 坑）

**根因**：宝塔默认无进程守护（keep-alive 是单独插件且默认关）；`geo-server` 收 `SIGTERM` 是优雅退出 `exit 0`，于是 systemd `Restart=on-failure` / supervisord `autorestart=unexpected` 都不认为它"异常退出"，不会拉起。

**现状**：升级脚本（`internal/domain/node/templates.go` 的 `nodeUpdateApplySh`）已据此改成显式 `supervisorctl/systemctl restart` + `stale_pids` 兜底（按 `/proc/exe` 带 `' (deleted)'` 精确杀宝塔拉起的旧实例），绝不 `supervisorctl restart all`（会炸整机其它 app）。

**但有一次性历史坑**：脚本改动是编进二进制的，所以"**本次升级仍跑旧脚本、下版起才生效**"。若卡在旧版本，本次升级后需手动重启一次。Linux 正常路径优先走进程内原地重启（`ReExecInPlace`，`syscall.Exec` 换映像、PID 不变，宝塔守护无感）。

#### Q4：装机最后一步报"未编译进 embedding 后端"（CGO）

**根因**：内置 embedding 后端（fastembed-go → onnxruntime_go）带 `//go:build cgo`，`CGO_ENABLED=0` 编出的是 stub。

**规避**：
- `deploy.ps1` 检测 zig 决定开 CGO（`zig cc -target` 交叉编译，需 `zcc.bat`/`zcxx.bat` 无空格 wrapper，因为 go cgo 把 `CC` 当单个 exec、不接受带空格命令）；
- 节点 `release.go` 的 `geo-server` **恒 CGO**（历史上的 `cgo_enabled` 开关已废除，因为旧 config 写死 false 救不了），`cgoToolchain` 解析顺序 原生 gcc → zig 回落 → fail-fast，绝不静默出 stub；
- `geoctl` 永远 `CGO=0`（不需要 embedding）；
- 中心机器须备 gcc 或 zig；宿主 Go 版本低于源码 `go.mod` 时用中心后台"自动安装 Go 工具链"（落 `storage/toolchain`，锁 `GOTOOLCHAIN=local`）。`vendor` 只免依赖联网，**不免** Go 工具链版本要求。

#### Q5：节点发布包越打越大（dist 陈旧产物膨胀）

**根因**：与 Q1 同根——tar 覆盖式升级不删旧文件，`source/cmd/geo-server/<app>/dist/assets` 逐版累积旧 Vite hash bundle，`//go:embed` 整棵 dist 致包单调膨胀。

**规避**：`deploy.ps1` 每次干净 build 后在各 `dist` 根写 `.distfiles` 清单（本次产物权威相对路径，LF、无 BOM）；`release.go` 的 `pruneStaleEmbedAssets` 据清单删不在内的文件（fail-open：无清单跳过、点文件跳过）。`//go:embed` 默认忽略点文件，所以 `.distfiles` 本身不会被嵌入。

#### Q6：替换运行中二进制损坏 / 报 ETXTBSY

Linux 替换运行中二进制必须用 `rename`（原子，旧进程持旧 inode），**绝不能 `cp` 覆盖**（会 ETXTBSY 或损坏）。`update.go` 的 `atomicReplace` 就是 rename。原地 `exec`（`ReExecInPlace`）成功后永不返回且 defer 不执行，所以**必须先优雅停机**（排空 in-flight、关 DB/Redis）再 exec；exec 后无法回滚，因此替换前必跑 `-version` 预检（`preflightStaged`）挡住坏二进制。Windows 前台 `.exe` 运行中无法覆盖，OTA 只到"下载+校验+解压+备份"，写 `update-apply.ps1` 提示人工（`UpdateManual` 阶段）。

#### Q7：自定义域名 HTTPS 握手报 internal error

变量证书由 nginx www worker **握手时现读**，私钥须 `chmod 0644`（`0600` 会握手 internal error）；acme 续期会把私钥重置回 `0600`，所以每次续期后都要再 chmod。共享 IP 时自定义域名站点**不要加 `default_server`**。证书写盘后无需 reload（变量证书现读），但新增/删除域名要走 reconciler 改 `server_name` 清单 + nginx reload。

#### Q8：自媒体队列堵死 / 同一篇被多发

- **单租户并发 `per_tenant_concurrency` 必须保持 1**：去重与"同账号同篇"幂等的并发兜底依赖同租户严格串行，调到 ≥2 会破坏去重、重现"选 5 发 30"，除非先给 `publish_records` 加唯一约束。
- worker 看门狗名额释放铁律：只在 `runWorker` 外层 select 后无条件释放一次两层名额，内层 goroutine 绝不碰 limiter。时序铁律：`publishTimeout`(6min) < `workerHardTimeout`(8min) < `staleRunningAfter`(12min)。
- 共享浏览器毒化级联：一个平台卡死被强杀会毒化共享 chromium，靠 `adapter.NewPageForAccount` 撞 `ErrBrowserUnresponsive` 即 `RecreateBrowser` 自愈。

#### Q9：编码相关（BOM / 换行）

`deploy.ps1` 所有文本用 `UTF8Encoding(false)` 无 BOM 写出；`.sh` 强制 LF；`.distfiles` LF 分隔。`release.go` 仍有 `stripBOM` 兜底，防 PowerShell 5.1 `Set-Content -Encoding UTF8` 带 BOM。验证码模型必须用 `common_old.onnx`（ddddocr 默认），`common.onnx` 是 beta、输出元数据有 bug。

### 二开提示 / 扩展点

- **加 geoctl 子命令**：在 `cmd/geoctl/` 新增 `xxx.go` 返回 `*cobra.Command`，在 `main.go` 用 `root.AddCommand` 注册。迁移/重置密码可复用 `db.MigrationsFS()` 与 convert 的 `config.Load` + `db.Open` 模式。注意注释里"规划中"的子命令尚未接线，别误以为可用。
- **新增 `GEO_*` 运行时开关**：集中在对应 domain 的 `service.go` 用 `os.Getenv` 读，并在本附录补一行说明；探针类变量请保持 `<PLATFORM>_<VERB>` 命名且**只在 `_test.go` 里读**，绝不让生产路径依赖环境变量。
- **新增随包文件**：必须同步三处——`deploy.ps1`（中心包）、`release.go` 的 `buildPackage` stageFile 列表（节点包）、`update.go` 的 `refreshSideFiles`（OTA 刷新），否则升级后旧节点拿不到新文件。
- **改升级脚本**：`templates.go` 的 `nodeUpdateApplySh`/`nodeUpdateApplyPs1` 是 Go 反引号常量，改动编进二进制，遵循"本次跑旧脚本、下版生效"的滞后规律，灰度时务必预留一次手动重启。
- **删调试工具**：发布前确认 `cmd/` 下不残留 `shotdbg`/`shotprobe`/`verifypub`/`minttoken`/`captcha-probe`（`minttoken` 含硬编码 secret）。节点 `release.go` 只编 `geo-server` 与 `geoctl`，但中心包仍可能误带——以仓库实际为准。

相关文件（均为绝对路径）：`E:\yxj_geo\geo_system\server\cmd\geoctl\main.go`、`E:\yxj_geo\geo_system\server\cmd\geoctl\convert.go`、`E:\yxj_geo\geo_system\server\internal\domain\convert\convert.go`、`E:\yxj_geo\geo_system\server\internal\domain\node\release.go`、`E:\yxj_geo\geo_system\server\internal\domain\node\update.go`、`E:\yxj_geo\geo_system\server\internal\domain\node\templates.go`、`E:\yxj_geo\geo_system\server\internal\infra\db\migrate.go`、`E:\yxj_geo\geo_system\server\deploy.ps1`、`E:\yxj_geo\geo_system\docs\selfmedia-browser-publisher-playbook.md`。
