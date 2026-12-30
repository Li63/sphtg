# 独立账号能力平台：实施与验收说明

## 交付结果

本目录新增三个彼此独立的项目，并保持 `geo_system/` 原项目运行时不被引用：

- `account-console`：唯一业务网站和持久化中心，保存用户、权限、平台账号、加密 Cookie、文章、任务、回答、引用、分析、证据和修复规则。
- `selfmedia-service`：无业务数据库的登录、账号检测、发文和人工接管工具。
- `metric-runner`：无业务数据库的 AI 登录、自动问答、回答采集、引用提取、分析和人工接管工具。

统一部署位于 `deploy/account-platform`。只有 Nginx 暴露 `127.0.0.1:8090`；网站 API、durable worker、PostgreSQL、Redis、MinIO、两个工具和两个执行器均在隔离网络中。

## 没有真实平台注册账号时如何使用

统一 Compose 默认配套 mock 浏览器执行器，用来验收完整业务逻辑，不会访问真实平台：

1. 管理员登录，创建普通用户并分配“自媒体”或“AI 测评”。
2. 使用预置 Sandbox 账号和已审核文章完成模拟发文。
3. 创建 AI 测评，查看逐问题回答、引用、品牌提及和汇总。
4. 验证工具删除或重建后，网站中的账号、任务和结果仍然存在。

真实平台目录已经独立固化：12 个自媒体平台和 7 个 AI 平台。它们均显示“未验证”，在提供专用测试账号并完成真实登录、dry-run 和小范围验收前，不应宣称可用。

## 启动

```bash
cd /Users/mac/work/geo_system/deploy/account-platform
cp .env.example .env
# 将全部 replace-with-* 改为互不相同的强随机值；如需演示，设置 CONSOLE_DEMO_MODE=true
docker compose --env-file .env up -d --build
docker compose ps
```

打开 `http://127.0.0.1:8090`。接口文档：

- 网站：`http://127.0.0.1:8090/docs`
- 自媒体工具：`selfmedia-service/docs/API.md`
- AI 工具：`metric-runner/docs/API.md`

## 页面主流程

### 管理员

进入“用户与授权”，创建成员、分配两项功能、禁用/启用成员或重置密码。角色权限和功能授权同时生效；普通用户只能看到自己创建的账号、文章、发布任务和 AI 测评。

### 平台账号

进入“平台账号”，按“选择平台 → 选择用途 → 开始登录平台 → 打开登录画面 → 完成扫码/验证码 → 保存并启用账号”操作。CookieBundle JSON 只保留为高级兼容入口。Cookie 使用 AES-GCM 加密，页面和工具日志不会返回明文。

### 自媒体发布

创建已审核文章，选择自己的健康账号后提交。网站 durable worker 为每个账号创建独立执行记录，工具凭 120 秒内、一次性的 grant 领取本次 Cookie。最终发布结果不明确时返回 `unknown`，不会自动重发。

### AI 测评

填写品牌、问题和 AI 平台后提交。页面保存并展示每个问题的回答正文、引用、品牌提及、情感和汇总。分析也可通过 `metric-runner` 的纯输入输出接口单独调用。

## 平台改版与稳定性策略

- 每次执行固化平台、适配器版本、DSL 规则版本和 SHA-256。
- 外部规则禁止 JavaScript、Python、Shell 和自定义网络请求，只允许安全 DSL 白名单动作。
- 失败证据通过网站签发的 MinIO 预签名 URL 上传；截图和 DOM 先脱敏，工具没有 MinIO 管理密钥。
- 可选外部修复模型只生成 draft 候选；输出再次经过 DSL 校验，不能自动上线。
- 规则必须经过账号健康 canary、人工审核和 10% → 50% → 100% 灰度，支持回滚。
- `sent/unknown` 后禁止自动重试；需要用户通过一次性 viewer ticket 人工核对或接管。
- 回调、凭据领取、证据上传分别使用精确主机白名单，防止 SSRF。

## 本地验收结果

- `account-console`：后端 9 项测试通过；Vue TypeScript 与生产构建通过。
- `selfmedia-service`：14 项测试通过。
- `metric-runner`：15 项测试通过。
- 边界审计通过：两个工具不存在 SQLite、GEO 数据连接和业务数据卷。
- 统一 Compose 12 个容器启动，健康检查通过。
- Docker mock E2E 通过：管理员登录、平台目录、模拟发文、AI 回答/引用回写、普通用户权限与数据隔离、独立 worker 领取任务。
- 浏览器页面验收通过：登录、工作台引导、平台账号登录说明、用户授权、AI 回答/引用/分析详情。

真实平台验收尚未执行，因为当前没有平台专用测试账号；这是外部验收条件，不影响 mock 全链路和三个项目的独立部署能力。
