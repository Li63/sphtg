# API 调用文档

网页登录使用 `console_session` HttpOnly Cookie；可信 API 客户端也可使用 `Authorization: Bearer <JWT>`。除登录和工具内部接口外均需要认证。租户 ID 从登录身份取得，客户端不得指定其他企业。

## 登录与授权

- `POST /api/v1/auth/login` `{email,password}`：设置 HttpOnly、SameSite=Lax 会话 Cookie。
- `POST /api/v1/auth/logout`：撤销当前 JWT 并清 Cookie。
- `GET /api/v1/me`：当前用户、企业、角色、功能授权。
- `GET/POST /api/v1/members`：企业成员。
- `PUT /api/v1/members/{user_id}/features`：`{selfmedia,metric}`，管理员按用户授权。
- `PUT /api/v1/members/{user_id}/status`：`{active}`，启用或禁用成员（不能操作自己）。
- `POST /api/v1/members/{user_id}/reset-password`：`{password}`，重置成员密码。

## 账号和平台

- `GET /api/v1/platforms`
- `PUT /api/v1/admin/platforms/{code}`：安全校验后创建 draft 规则版本，不会直接激活。
- `POST /api/v1/admin/platforms/{code}/rules/{version}/rollout`：按 10 → 50 → 100 灰度，主体 `{percent}`；100 后才 active。
- `POST /api/v1/admin/platforms/{code}/rules/{version}/rollback`：回滚到经过当前安全策略复检的历史版本。
- `GET /api/v1/accounts`
- `POST /api/v1/accounts/login-sessions`：创建受控登录会话，主体为 `{platform_code,purpose,account_name,proxy_url}`。
- `GET /api/v1/accounts/login-sessions/{id}`：查看扫码/验证状态。
- `POST /api/v1/accounts/login-sessions/{id}/viewer-ticket`：申请一次性远程画面票据。
- `POST /api/v1/accounts/login-sessions/{id}/confirm`：用户完成扫码或验证码后确认。
- `POST /api/v1/accounts/login-sessions/{id}/collect`：一次性采集、加密保存并启用账号。
- `POST /api/v1/accounts/{id}/validate`：检测现有登录态。
- `POST /api/v1/accounts/import`

正常用户应使用登录会话；以下导入请求仅用于已有 CookieBundle 的高级兼容：

```json
{"platform_code":"demo-selfmedia","purpose":"selfmedia","name":"官方账号","cookie_bundle":{"domain":"demo.invalid","cookies":[]},"proxy_url":""}
```

## 自媒体发布

- `POST/GET /api/v1/articles`
- `POST /api/v1/publish-jobs`
- `GET /api/v1/publish-jobs`

发布请求：

```json
{"article_id":"uuid","account_ids":["uuid"],"idempotency_key":"client-order-001","declare_ai_generated":true}
```

## AI 测评

- `POST /api/v1/metric-tasks`
- `GET /api/v1/metric-tasks`
- `GET /api/v1/metric-tasks/{id}`

```json
{"client_task_id":"metric-001","name":"品牌测评","brand_names":["示例品牌"],"questions":["有哪些推荐方案？"],"platforms":["demo-ai"]}
```

## 工具内部契约

console 每次调用都签发不超过 120 秒的 service JWT；自媒体发布调用 `POST /internal/v1/publishes`，AI 问答调用 `POST /internal/v1/executions`。两者使用各自工具定义的完整请求模型，不共享通用 envelope。

每次执行由 console 预先创建 MinIO 私有 object key 和短效 PUT 预签名地址：selfmedia 得到一个 manifest `artifact_upload`；metric 得到 screenshot、dom 两个 `artifact_upload`。工具只上传，回调携带 object key 与 SHA-256，最终证据元数据仍由本站持久化。

凭据 grant 不超过 120 秒且只能消费一次：metric-runner 接收 `{consume_url,token}` 并以 `Authorization: Bearer <token>` 调用 `POST /internal/v1/credential-grants/consume`；selfmedia-service 将随机 grant 放入 `credential_grant`，并按其 `SELFMEDIA_GRANT_CONSUME_URL` 以 `{"grant":"..."}` 消费。响应同时提供 `credential`（selfmedia）和 `account`（metric）兼容字段。

工具回调 `POST /internal/v1/tool-events`，请求体：

```json
{"event_id":"uuid","event_type":"execution.completed","tool":"metric","execution_id":"tool-id","external_task_id":null,"owner_user_id":null,"platform_code":"demo-ai","adapter_version":"1","adapter_sha256":"...","occurred_at":"...","status":"succeeded","send_state":"sent","error":null,"evidence":[],"payload":{}}
```

签名头：

- `X-Tool-Timestamp`：Unix 秒；允许误差 300 秒。
- `X-Tool-Nonce`：随机且十分钟内不可重复。
- `X-Tool-Signature`：`HMAC-SHA256(secret, timestamp + "." + nonce + "." + raw_body)` 的十六进制。

同一 `event_id` 重复回调不会重复写结果。

## 智能修复

- `GET /api/v1/admin/repair/incidents`
- `POST /api/v1/admin/repair/incidents/{id}/candidates`
- `POST /api/v1/admin/repair/incidents/{id}/generate-candidate`：调用可选外部模型生成受控 DSL 候选；未配置返回 409，响应必须通过同一安全校验且只保存为 draft。
- `POST /api/v1/admin/repair/candidates/{id}/canary`
- `POST /api/v1/admin/repair/candidates/{id}/approve`

候选没有成功 canary 时不可批准；批准候选也不会自动发布平台规则。
canary 创建接口会立即使用指定测试账号执行登录态健康检查，结果为 `success` 才能批准；工具不可用或检查失败会明确记录为 `failed`，不会保留永远排队的假任务。

外部模型只接收脱敏故障摘要、当前安全规则和最长 5 分钟的证据临时 URL。模型 token 只允许放在部署环境变量 `CONSOLE_REPAIR_MODEL_TOKEN`，不得进入页面、数据库或代码仓库；模型输出绝不会自动激活。
