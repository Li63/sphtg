# 部署与安全边界

生产拓扑为 `web/api + console worker + PostgreSQL + Redis + MinIO + 两个无状态工具`。PostgreSQL 是唯一结构化业务真相来源；MinIO 是唯一大文件真相来源。

- API/worker/工具放在私网，只有 account-console Web/API 经过 HTTPS 网关开放。
- 工具不映射宿主端口，不挂业务数据卷，不记录请求体。
- Cookie 使用 HttpOnly、Secure、SameSite=Lax。
- AES-GCM 主密钥应来自 Secret Manager；轮换时按 `key_version` 后台重加密。
- MinIO bucket 保持 private，只通过十分钟以内预签名 URL 访问。
- 两个工具必须能访问预签名 URL 中的 `CONSOLE_MINIO_ENDPOINT`；集成部署应让 console、工具和 MinIO 处于共享私网，不能把仅 console 可解析的地址签入 URL。
- PostgreSQL 任务领取使用 lease；worker 异常后可恢复。Redis 仅做加速和短时防重放。
- 工具回调必须通过 timestamp、nonce、HMAC 和 event_id 四层校验。
- 可选外部修复模型通过 `CONSOLE_REPAIR_MODEL_URL/TOKEN` 配置；key 只存在部署 Secret 环境变量。未配置时生成候选接口明确拒绝，任何模型输出仍需安全校验、人工审核和 canary。
- `CONSOLE_SELFMEDIA_JWT_SECRET/AUDIENCE` 必须匹配工具的 `SELFMEDIA_SERVICE_JWT_SECRET/AUDIENCE`；metric 同理。
- `CONSOLE_SELFMEDIA_CALLBACK_SECRET` 匹配 `SELFMEDIA_SIGNING_SECRET`，`CONSOLE_METRIC_CALLBACK_SECRET` 匹配 `METRIC_CALLBACK_HMAC_SECRET`。
- 工具必须能访问 `CONSOLE_INTERNAL_BASE_URL`。selfmedia 还需把 `SELFMEDIA_GRANT_CONSUME_URL` 指向 `/internal/v1/credential-grants/consume`，并将 callback 主机加入 allow-list。

升级顺序：备份 → `alembic upgrade head` → 更新 API/worker → 更新工具。平台规则使用不可变版本，新任务固定版本，回滚只切 active 指针。
