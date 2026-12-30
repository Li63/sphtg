# 账号能力中心（account-console）

独立的网站与唯一业务数据中心，统一管理用户授权、平台账号、自媒体文章与发布任务、AI 平台自动问答、回答分析和智能修复。它不读取、不迁移 GEO 数据。

## 一键启动

```bash
cp .env.example .env
# 修改 .env 中全部密码与密钥
docker compose up -d --build
```

打开 `http://127.0.0.1:8090/`。本地默认演示账号：`admin@example.com / Admin123!`。默认 `CONSOLE_DEMO_MODE=true`，已预置 Sandbox 自媒体账号、AI 账号和已审核文章，可以直接完成发布与测评闭环，不访问真实平台。

本站还固化了一份独立真实平台能力目录（自媒体 12 个、AI 7 个），只包含平台 code、名称、用途和空安全规则，不运行时读取 GEO，也没有迁移 GEO 的账号、Cookie、任务或历史数据。真实平台默认标记“未验证”；必须用专用测试账号逐平台验收登录、发布/问答和回调后，才能对外宣称可用。

生产环境必须：

- 设置强随机 JWT、主加密密钥、两套工具 service JWT 密钥和回调 HMAC 密钥，并与对应工具配置保持一致；
- 将 `CONSOLE_COOKIE_SECURE=true` 并通过 HTTPS 访问；
- 将两个工具 URL 指向实现内部执行契约的私网服务；
- 设置 `CONSOLE_DEMO_MODE=false`；
- 备份 PostgreSQL 与 MinIO，Redis 不作为业务真相来源。

## 使用逻辑

1. 系统管理员创建企业；企业管理员添加成员，并为普通用户单独分配“自媒体”或“AI 测评”功能。
2. 在“平台账号”选择平台和用途，点击“开始登录平台”，在受控窗口中扫码/输入验证码，确认后点击“保存并启用账号”。本站只接收一次登录态并用 AES-256-GCM 加密；CookieBundle 手工导入仅放在高级兼容入口。
3. 自媒体发布：准备已审核文章 → 选择健康账号 → 创建任务 → console worker 调用无状态工具 → 结果回写本站。
4. AI 测评：填写品牌和问题 → 选择健康 AI 账号 → 工具逐题获取回答 → 本站保存引用、品牌提及和汇总。
5. 工具失败会形成 repair incident；修复候选必须经过人工审核、测试账号灰度后才能批准。

## 数据边界

- PostgreSQL：用户、授权、账号元数据、加密凭据、文章、任务、回答、规则版本、审计与修复记录。
- MinIO：截图、DOM、trace、报告和媒体文件；数据库只保存 object key 与摘要。
- Redis：会话黑名单、回调 nonce、viewer ticket、实时进度；Redis 清空不会丢业务数据。
- selfmedia/metric 工具：无业务数据库，凭一次性 execution grant 读取本次执行数据。

详细接口见 [docs/API.zh-CN.md](docs/API.zh-CN.md)，部署边界见 [docs/DEPLOYMENT.zh-CN.md](docs/DEPLOYMENT.zh-CN.md)。
