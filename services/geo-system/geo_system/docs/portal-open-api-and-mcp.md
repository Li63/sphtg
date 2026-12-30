# GEO 企业门户开放 API 与内置 MCP Server 接入指南

本文档面向企业客户、系统集成开发者与 AI Agent（如 Claude Desktop、Cursor、Dify、自研 Agent）维护者，介绍如何通过 **API Key** 调用 GEO 企业门户 REST API（`/api/v1/portal/*`），以及如何接入内置的 **Streamable HTTP MCP Server**（`/mcp/v1`，遵循 MCP `2025-03-26` 规范）。

---

## 1. API Key 创建与鉴权

### 1.1 创建 API Key

企业管理员（`org_admin`）可在门户后台 **「开放接入 / API Key 管理」** 中创建密钥。每个 API Key 具有以下特征：

- 前缀格式：`geo_pk_...`（创建时仅展示一次明文，请妥善保存于环境变量或密钥管理系统，切勿提交到代码仓库）。
- 权限继承：API Key 严格绑定所属企业租户（`tenant_id`）及签发角色（`org_admin` 或只读 `org_user`），与门户登录态共用同一套 `PortalReadOnlyGuard`、`TenantGate`、`StorefrontGate`、`CertVerifiedGate` 安全门禁。
- 自举隔离：通过 MCP 通道无法访问 `/api/v1/portal/api-keys*`（防止 Agent 自行提权或签发新密钥）。

### 1.2 请求头鉴权方式

支持以下两种标准请求头（任选其一，推荐 `Authorization: Bearer`）：

```http
Authorization: Bearer geo_pk_xxxxxxxxxxxxxxxxxxxxxxxx
```

或：

```http
X-API-Key: geo_pk_xxxxxxxxxxxxxxxxxxxxxxxx
```

---

## 2. 限流、幂等键与安全边界

### 2.1 频率限制

- 平台按企业与 API Key 维度进行速率限制，触发限流时返回 `429 Too Many Requests`。
- 建议客户端对只读 `GET` 请求采用指数退避重试；**严禁对不可逆对外发布/扣费写请求做无幂等键的自动重试**。

### 2.2 幂等键（`Idempotency-Key`）

对以下高风险写操作，务必传入唯一 `Idempotency-Key`（建议格式 `<业务动作>-<对象ID>-<唯一批次号>`，例如 `sm-pub-art101-acc5-20260501`）：

- 自媒体发文派发：`POST /api/v1/portal/selfmedia/dispatch`（MCP 工具 `dispatch_selfmedia_publish`）
- 自定义站点直发：`POST /api/v1/portal/customsite/dispatch`（MCP 工具 `dispatch_customsite_publish`）
- 媒体广场下单：`POST /api/v1/portal/media-square/orders`（MCP 工具 `place_media_square_order`）
- 站群直发/任务：`POST /api/v1/portal/station-group/publish`、`POST /api/v1/portal/station-group/tasks`
- 异步文章/生图/评测创建：`generate_article_async`、`submit_ai_image_job`、`create_metric_task`

MCP 高风险工具已内置可选 `idempotency_key` 入参，服务端会自动将其透传为内部请求头 `Idempotency-Key`，并在内部调用中附带 `X-Request-Source: mcp` 审计标识。

---

## 3. 内置远程 MCP Server（Streamable HTTP）

GEO 服务端内置零外部依赖的远程 MCP Server，协议版本为 **`2025-03-26`**（JSON-RPC 2.0 over Streamable HTTP）。

| 项目 | 说明 |
| --- | --- |
| 端点地址 | `POST https://<你的域名>/mcp/v1` |
| 鉴权方式 | `Authorization: Bearer geo_pk_...` 或 `X-API-Key: geo_pk_...` |
| 模块过滤 | 可选查询参数 `?modules=workspace,knowledge,articles,metric` |
| 会话头 | `initialize` 响应会下发 `Mcp-Session-Id` |
| 通知请求 | 无 `id` 的 JSON-RPC 通知（如 `notifications/initialized`）返回 `202 Accepted` |
| `GET /mcp/v1` | 返回 `405 Method Not Allowed`（`Allow: POST, DELETE`），避免无服务端推送时挂起连接 |
| `DELETE /mcp/v1` | 返回 `204 No Content`，用于显式结束无状态会话 |

### 3.1 分层工具架构与 `?modules=` 过滤

为了兼顾大模型上下文窗口占用与长尾接口覆盖率，MCP Server 采用 **两层混合工具架构**：

1. **Layer 1（核心语义工具，约 42 个）**：按 7 个高频业务模块组织：
   - `workspace`：企业资料、首页概览、钱包余额、AI 就绪度
   - `knowledge`：知识库列表/语义检索/创建/网页导入、关键词词组
   - `articles`：文章 CRUD、异步 AI 生成、审核通过、配图就绪检查、批量任务
   - `gallery`：图库检索、远程 URL 登记、异步 AI 生图提交与查询
   - `publish`：自媒体账号与记录查询、安全试跑（`dry-run`）、自媒体/自定义站点/媒体广场/站群发布
   - `sites`：AI 官网站点、页面、访客留资线索、AI 客服会话
   - `metric`：GEO AI 测效果看板、平台趋势、评测任务管理
2. **Layer 2（动态发现与受控调用，`meta` 模块，始终启用）**：
   - `portal_discover_endpoints`：检索覆盖 20 个模块的完整 Portal REST API 目录
   - `portal_call_api`：受控调用任意 `/api/v1/portal/*` 接口（严格防路径穿越、屏蔽 `/api-keys` 及 `*/viewer` WebSocket 端点）

通过 URL 查询参数 `?modules=` 可按场景裁剪 Layer 1 工具集，大幅节省 Token，同时始终保留 `meta` 层的两个工具：

```text
https://<你的域名>/mcp/v1?modules=knowledge,articles,metric
```

当调用方为只读成员（`org_user`）时，`tools/list` 会自动隐藏所有写工具，且 `tools/call` 与 `PortalReadOnlyGuard` 会双重拦截写请求。

### 3.2 内置 MCP Resources 与 Prompts

**Resources（`resources/list` / `resources/read`）**：

- `geo://org/profile`：读取当前企业档案与认证状态
- `geo://dashboard/overview`：读取门户工作台全景概览
- `geo://catalog/endpoints`：读取当前角色可访问的完整 Portal API 目录（JSON）

**Prompts（`prompts/list` / `prompts/get`）**：

- `geo_content_pipeline`（参数：`topic`，可选 `keyword_group_id`）：查知识库事实 -> 选词组 -> 异步生文 -> 核验配图
- `geo_metric_checkup`（参数：可选 `focus_platform`）：GEO 品牌可见度看板 + 平台趋势 + 任务归因体检
- `geo_safe_publish_check`（参数：`article_id`，可选 `platform`）：发文前只读安全核验清单（内容、配图、账号健康度、防重查记录）

---

## 4. 客户端接入示例

### 4.1 Cursor（`.cursor/mcp.json`）

```json
{
  "mcpServers": {
    "geo-portal": {
      "url": "https://your-geo-domain.com/mcp/v1?modules=workspace,knowledge,articles,metric",
      "headers": {
        "Authorization": "Bearer geo_pk_your_api_key"
      }
    }
  }
}
```

### 4.2 Claude Desktop（通过 `mcp-remote` 桥接远程 Streamable HTTP）

```json
{
  "mcpServers": {
    "geo-portal": {
      "command": "npx",
      "args": [
        "-y",
        "mcp-remote",
        "https://your-geo-domain.com/mcp/v1?modules=workspace,knowledge,articles,publish,metric",
        "--header",
        "Authorization: Bearer ${GEO_API_KEY}"
      ],
      "env": {
        "GEO_API_KEY": "geo_pk_your_api_key"
      }
    }
  }
}
```

### 4.3 Dify（MCP 工具插件 / Streamable HTTP）

在 Dify 的「工具 -> MCP」中新增远程服务：

- **Server URL**：`https://your-geo-domain.com/mcp/v1?modules=knowledge,articles,metric`
- **Transport**：`Streamable HTTP`
- **Headers**：`Authorization: Bearer geo_pk_your_api_key`

### 4.4 `curl` 快速联调

```bash
# 1. 初始化握手
curl -i -X POST "https://your-geo-domain.com/mcp/v1?modules=articles,metric" \
  -H "Authorization: Bearer geo_pk_your_api_key" \
  -H "Content-Type: application/json" \
  -d '{
    "jsonrpc": "2.0",
    "id": 1,
    "method": "initialize",
    "params": {
      "protocolVersion": "2025-03-26",
      "clientInfo": {"name": "curl-demo", "version": "1.0"}
    }
  }'

# 2. 列出可用工具
curl -s -X POST "https://your-geo-domain.com/mcp/v1?modules=articles,metric" \
  -H "Authorization: Bearer geo_pk_your_api_key" \
  -H "Content-Type: application/json" \
  -d '{"jsonrpc":"2.0","id":2,"method":"tools/list"}'

# 3. 调用语义工具（分页查文章）
curl -s -X POST "https://your-geo-domain.com/mcp/v1" \
  -H "Authorization: Bearer geo_pk_your_api_key" \
  -H "Content-Type: application/json" \
  -d '{
    "jsonrpc": "2.0",
    "id": 3,
    "method": "tools/call",
    "params": {
      "name": "list_articles",
      "arguments": {"page": 1, "page_size": 10}
    }
  }'
```

---

## 5. 核心工具目录速览

| 模块 | 代表工具 | 读写属性 |
| --- | --- | --- |
| `workspace` | `get_portal_me`, `get_org_profile`, `get_dashboard_overview`, `get_wallet_summary`, `get_ai_readiness` | 只读 |
| `knowledge` | `list_knowledge`, `search_knowledge`, `create_knowledge`, `import_knowledge_url`, `list_keyword_groups`, `create_keyword_group` | 读/写 |
| `articles` | `list_articles`, `get_article`, `create_article`, `update_article`, `generate_article_async`, `approve_article`, `check_articles_image_status`, `list_batch_tasks`, `get_batch_task` | 读/写 |
| `gallery` | `list_gallery_images`, `register_gallery_image_url`, `submit_ai_image_job`, `get_ai_image_job` | 读/写 |
| `publish` | `list_selfmedia_accounts`, `list_selfmedia_records`, `dry_run_selfmedia_publish`, `dispatch_selfmedia_publish`, `list_customsite_sites`, `dispatch_customsite_publish`, `list_media_square_resources`, `place_media_square_order`, `list_station_group_subsites` | 读/高风险写 |
| `sites` | `list_sites`, `list_site_pages`, `list_leads`, `list_chat_sessions` | 只读 |
| `metric` | `get_metric_dashboard_summary`, `get_metric_platform_trend`, `list_metric_tasks`, `get_metric_task`, `create_metric_task` | 读/写 |
| `meta` | `portal_discover_endpoints`, `portal_call_api` | 动态发现/受控调用 |

---

## 6. 真实对外发布安全规范（必读）

任何对外发文（自媒体派发、自定义站点直发、媒体广场下单、站群发布）均属于**不可逆外部副作用**，在 Agent 编排或自动化脚本中必须遵守以下安全红线：

1. **发布前强制查重**：调用 `dispatch_selfmedia_publish` 前，必须先调用 `list_selfmedia_records(article_id=..., account_id=...)` 检查同一篇文章是否已在目标账号下存在 `running`、`success` 或 `unknown` 状态记录；存在即阻断，严禁重复发布。
2. **先核验配图与审核状态**：调用 `get_article` 与 `check_articles_image_status`，确认文章已审核通过且封面/正文配图就绪。
3. **优先试跑（Dry-Run）**：首次对接新账号或新排版时，优先使用 `dry_run_selfmedia_publish`（真站填表并停在最终提交按钮前），验证无误后再执行真实发布。
4. **必须传入唯一 `idempotency_key`**：避免网络超时或 Agent 重试触发重复发文或重复扣费。
5. **未知回执禁止自动重试**：若返回 `unknown` 状态或超时，说明平台侧可能已收稿，必须人工核验平台后台，严禁循环重试导致封号。
6. **最小权限原则**：仅做数据分析、SEO/GEO 复盘或内容巡检的 Agent，请务必签发只读 `org_user` API Key，并通过 `?modules=workspace,knowledge,articles,metric` 收缩工具面。

