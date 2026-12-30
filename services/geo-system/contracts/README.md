# 独立账号平台内部契约 v1

本目录是 `account-console`、`selfmedia-service` 与 `metric-runner` 的共享契约源。
三个项目可以独立构建和部署，但必须遵守这里定义的字段、状态和安全约束。

## 通用请求头

- `Authorization: Bearer <service-jwt>`：服务令牌必须包含 `aud`、`exp`、`iat`、`jti`。
- `X-Correlation-ID`：由网站生成并在整条调用链透传。
- `Idempotency-Key`：所有创建登录会话和执行任务的请求必须携带。

工具服务不得信任浏览器直接提供的用户身份。`owner_user_id`、`external_account_id`、
`external_task_id` 仅用于关联，授权以网站签发的服务令牌和 execution grant 为准。

## 状态

登录会话状态：

`pending -> waiting -> completed | failed | expired | cancelled`

执行状态：

`queued -> running -> takeover_required -> running -> succeeded | failed | unknown | cancelled`

`unknown` 表示最终发送或发布动作可能已经发生，但无法可靠确认结果。该状态禁止自动重试。

发送状态：

- `not_started`：尚未进入最终发送动作，可以安全重试。
- `prepared`：内容已填写但尚未发送，可以在校验后重试。
- `sent`：已确认触发最终动作，禁止自动重发。
- `unknown`：不确定是否已触发最终动作，禁止自动重发并要求人工核对。

## 一次性 execution grant

网站创建执行任务时签发有效期不超过 120 秒的 JWT，claims 至少包含：

```json
{
  "iss": "account-console",
  "aud": "selfmedia-service",
  "jti": "one-time-id",
  "execution_id": "exec-id",
  "owner_user_id": "user-id",
  "account_id": "account-id",
  "platform_code": "toutiao",
  "scope": ["credential:read-once"]
}
```

工具通过网站内部接口消费 grant 并读取一次凭据。网站必须原子标记 `jti` 已消费；再次消费返回
`410 Gone`。工具只在浏览器上下文内存中使用凭据，不得写日志或业务存储。

## 工具事件

工具异步回调 `POST /internal/v1/tool-events`。请求体必须符合
[`tool-event.schema.json`](./tool-event.schema.json)，并包含：

- `X-Tool-Timestamp`：Unix 秒，允许时钟偏差 300 秒。
- `X-Tool-Nonce`：5 分钟内不可重复。
- `X-Tool-Signature`：`HMAC-SHA256(secret, timestamp + "." + nonce + "." + raw_body)`。

网站按 `event_id` 幂等保存事件，重复回调返回 200。

## 安全自愈 DSL

模型和人工轨迹只能生成符合 [`adapter-dsl.schema.json`](./adapter-dsl.schema.json) 的动作。
允许动作限定为导航、点击、填写、按键、滚动、等待和断言。禁止任意 JavaScript、Python、Shell、
自定义网络请求、文件读取及跨出平台允许域名的导航。

在 `send_state` 为 `sent` 或 `unknown` 时，执行器必须拒绝任何带
`final_action=true` 的修复动作。

## 错误响应

HTTP 错误采用 RFC 7807，并扩展：

```json
{
  "type": "about:blank",
  "title": "Platform execution failed",
  "status": 409,
  "detail": "The final action may already have been submitted",
  "code": "result_unknown",
  "retryable": false,
  "correlation_id": "...",
  "takeover_required": true
}
```

稳定业务错误码：`login_required`、`captcha`、`rate_limit`、`content_rejected`、
`account_banned`、`platform_down`、`adapter_open`、`takeover_required`、
`session_lost`、`result_unknown`、`unsupported`、`unknown`。
