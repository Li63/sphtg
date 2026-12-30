# 来客营销伴侣系统 · 一期（P0）前后端接口契约 v1.0（定死禁改）

> **强制约束**：本文件为后端（Sol）与前端（Gemini）的一期唯一契约。路径、HTTP 方法、请求头、JSON 字段名、错误码、枚举值与数值精度**禁止私自修改**。

---

## 1. 通用约定

- **Base URL**：`http://127.0.0.1:8000`（前端开发代理 `/api` 与 `/ws` 至此地址）
- **统一响应信封**：
  ```json
  {
    "code": 0,
    "message": "ok",
    "request_id": "req_xxxx",
    "data": {}
  }
  ```
- **错误响应**：HTTP 状态码保持语义化（`400/401/403/404/409/422/500`）或业务码非 `0`，统一返回上述信封结构（`code != 0`, `message` 为可读中文原因）。
- **公共请求头**：
  - `Authorization: Bearer <access_token>`
  - `X-Brand-Host: <host>`（贴牌域名识别，默认 `localhost`）
  - `X-Idempotency-Key: <string>`（所有扣费、划拨、任务提交、混剪、发布提交均支持并按需校验幂等）
- **数值与时间精度**：
  - 算力点数：`string` 类型 2 位定点小数，如 `"1440.00"`、`"-50.00"`（后端用 `Decimal`，严禁 float 精度丢失）。
  - 金额（分）：整数 `int`。
  - 时间：ISO 8601 北京时间字符串，如 `"2026-12-30T10:30:00+08:00"`。
- **错误码约定**：
  - `0`：成功
  - `10001`：未登录或 Token 失效
  - `10002`：账号已停用或并发登录受限
  - `10003`：无权访问（跨租户/跨角色越权）
  - `20001`：应用未授权
  - `20002`：商家账号已过期
  - `20003`：算力余额不足
  - `20004`：素材存储空间不足
  - `20005`：该模型规格尚未定价（禁止按 0 点放行）
  - `30001`：代理客户数量配额不足
  - `30002`：代理总存储空间或单客户存储上限超限
  - `40001`：业务校验失败（参数/状态非法）
  - `40004`：资源不存在
  - `40009`：幂等冲突 / 重复记录

---

## 2. 15 个标准应用编码（`app_code`）与种子演示账号

### 2.1 标准应用清单（15 项，顺序严格对齐商家手册）
1. `matrix`（短视频矩阵，可定价，**一期实现**）
2. `live`（实景无人直播，可定价，**一期实现**）
3. `store_qr`（视频号爆店码，**仅说明无计价行**，仍需授权）
4. `nfc`（NFC 碰一碰，可定价）
5. `digital_human`（AI 数字人克隆，可定价）
6. `crm`（CRM 系统，**仅说明无计价行**，仍需授权）
7. `viral_clone`（一键追爆，可定价）
8. `moments_ad`（朋友圈广告，可定价）
9. `geo`（GEO 优化系统，复用已有系统入口，一期预留跳转位）
10. `geo_city`（GEO 城市分站，待核覆盖）
11. `group_buy`（视频号团购，可定价）
12. `shop_review`（AI 探店视频，可定价）
13. `short_drama`（AI 短剧带货，可定价）
14. `ecom_detail`（AI 电商详情页，可定价）
15. `map_leads`（地图获客，可定价）

### 2.2 种子演示账号（数据库初始化自动写入，便于立即联调与验收）
| 端别 | 账号 (`username`) | 密码 (`password`) | 说明 |
| --- | --- | --- | --- |
| 总后台 (`admin`) | `admin` | `Admin@123456` | 平台超级管理员 |
| 普通代理 (`normal_agent`) | `agent_normal` | `Agent@123456` | 渠道服务商，客户上限 50、总空间 50GB、单客上限 10GB、可分配算力 `50000.00` |
| 贴牌代理 (`oem_agent`) | `agent_oem` | `Agent@123456` | 品牌贴牌商，独立域名 `brand.demo.local`、品牌名「星火增长云」、支持自有百炼与品牌定制 |
| 直属商家 (`merchant`) | `coffee_direct` | `Merchant@123456` | 「拾光咖啡（直属演示店）」，已授权 `matrix,live,geo,crm`，余额 `10000.00`，预置一笔扣 `1440.00` 退 `960.00` 净耗 `480.00` 的历史对账任务 |
| 代理商家 (`merchant`) | `window_oem` | `Merchant@123456` | 「静界门窗展厅（贴牌代理店）」，归属 `agent_oem`，已授权 `matrix,live,store_qr`，余额 `8000.00`，预置门窗展厅实景直播场景与话术/关键词 |

---

## 3. 认证、品牌与通用工作台接口

### 3.1 `GET /api/v1/public/brand-config?host=<domain>`
- 返回：`{ brand_name, domain, icp_no, login_title, brand_logo_url, login_logo_url, favicon_url, login_banner_url, login_bg_url, bg_opacity, portal_hint }`

### 3.2 `POST /api/v1/auth/login`
- 请求：`{ username, password, portal? }`（`portal` 可选：`admin | agent | merchant`）
- 返回：`{ access_token, token_type: "bearer", user: { id, username, role, display_name, agent_type?, merchant_id?, agent_id?, impersonated_by? } }`

### 3.3 `GET /api/v1/auth/me`
- 返回当前登录身份、权限、若为代查则返回 `impersonated_by` 与只读/告警标记。

### 3.4 `POST /api/v1/auth/impersonate`
- 角色：仅 `admin`（可代查任意代理/商家）或 `agent`（仅可代查名下商家）。
- 请求：`{ target_type: "agent" | "merchant", target_id: number, reason: string }`
- 返回：新的短期 `access_token`（含 `impersonated_by`），并写入 `impersonation_audit_logs`。

---

## 4. 总后台接口（`/api/v1/admin/...`）

- `GET /api/v1/admin/overview`：平台经营概览（代理数、直属/代理商家数、总消耗/退回、近 7/30 天趋势、待处理提醒）。
- `GET /api/v1/admin/agents` / `POST /api/v1/admin/agents` / `PATCH /api/v1/admin/agents/{id}`：
  - 字段：`username, password?, name, phone, agent_type(normal|oem), status(active|disabled), max_merchants, total_storage_mb, max_single_merchant_storage_mb, allowed_app_codes[], credit_balance, brand_domain?, brand_name?`。
- `POST /api/v1/admin/agents/{id}/credits/adjust`：请求 `{ delta_points: string, reason: string }` + 幂等头；返回新余额与代理流水 ID。
- `GET /api/v1/admin/merchants` / `POST /api/v1/admin/merchants` / `PATCH /api/v1/admin/merchants/{id}`：
  - 字段：`username, password?, name, phone, owner_type(direct|normal_agent|oem_agent), agent_id?, status(active|disabled), allow_multi_login(bool), expires_at, storage_limit_mb, authorized_app_codes[]`。
- `POST /api/v1/admin/merchants/{id}/credits/adjust`：直属/平台给客户调整算力（支持正负 2 位小数 + 原因 + 幂等）。
- `GET /api/v1/admin/apps` & `PATCH /api/v1/admin/apps/{app_code}`：15 个应用清单、展示名、是否可定价（`billable`）、功能说明、服务配置（百炼/OSS/ICE 状态）。
- `GET /api/v1/admin/pricing/specs` & `PUT /api/v1/admin/pricing/specs/batch`：
  - 规格字段：`id, app_code, service_type, model_code, spec_key, spec_label, billing_unit(call|second|image|item), base_price_points(string|null), status(active|unpriced), max_ref_images(int)`。
  - `GET /api/v1/admin/pricing/logs`：定价变更记录。
- `GET /api/v1/admin/ledgers`：平台全局流水（区分 `agent` 与 `merchant` 账本）。

---

## 5. 代理端接口（`/api/v1/agent/...`，普通代理 & 贴牌代理共用）

- `GET /api/v1/agent/overview`：可分配算力、剩余客户名额、剩余总空间/单客上限、获批应用、近 7/30 天用量趋势、7 天内到期 & 算力不足待跟进列表。
- `GET /api/v1/agent/merchants` / `POST /api/v1/agent/merchants` / `PATCH /api/v1/agent/merchants/{id}`：
  - 支持按 `username` / `phone` 查重、到期/算力不足筛选；开户强校验：
    1）`authorized_app_codes` 必须是代理 `allowed_app_codes` 子集；
    2）未超代理 `max_merchants`；
    3）`storage_limit_mb <= max_single_merchant_storage_mb` 且累计不超 `total_storage_mb`。
- `POST /api/v1/agent/merchants/{id}/credits/adjust`：代理给名下商家划拨/收回算力（`delta_points` 正负两位小数 + `reason` + 幂等），原子更新代理余额与客户余额并写入两套流水。
- `GET /api/v1/agent/pricing/specs` & `PUT /api/v1/agent/pricing/specs/batch` & `POST /api/v1/agent/pricing/quote`：
  - 支持按规格设置 `pricing_mode(follow|markup_pct)`、`markup_pct`（如 `20.00`），批量应用并记录变更历史。
  - `quote` 请求 `{ spec_id, quantity }`，返回 `{ base_unit_price, sale_unit_price, base_total, sale_total, estimated_commission, billing_unit }`（例：底价 `10.00`、加价 `20%` → 售价 `12.00`，数量 `5` → 总成本 `50.00`、客户收 `60.00`、差额 `10.00`）。
- `GET /api/v1/agent/pricing/logs`：项目价格与接口来源变更记录。
- `GET /api/v1/agent/settlement/summary` & `GET /api/v1/agent/settlement/details`：
  - 汇总返回：`{ pending_points, settled_net_points, pending_clawback_points, clawed_back_points }`。
  - 明细按 `task_id` 展示客户扣费、退回、服务来源（`platform|oem_own`）、自有百炼全额返还/平台差价与冲回状态。
- `GET /api/v1/agent/ledgers/self`（代理自身账户流水）与 `GET /api/v1/agent/ledgers/merchants`（下属客户消耗与退回流水）。
- **贴牌代理专属（`agent_type == "oem"`）**：
  - `GET /api/v1/agent/oem/brand` & `PUT /api/v1/agent/oem/brand`：独立域名、品牌名、备案号、登录标题、品牌 Logo、登录 Logo、浏览器图标、配图/背景/透明度。
  - `GET /api/v1/agent/oem/project-configs` & `PUT /api/v1/agent/oem/project-configs/{app_code}`：按项目切换 `service_source(platform|oem_own)`、配置自有百炼凭据（返回严格脱敏，留空不覆盖）、地域、业务空间，以及查看公共 ICE 剪辑与北京私有 OSS 依赖状态；变更写入审计日志。

---

## 6. 商家端公共接口（`/api/v1/merchant/...`）

- `GET /api/v1/merchant/workspace`：商家基础信息、可用算力、到期时间、已用/预占/总空间、已授权应用列表（带搜索）、四步新手引导状态、近 7/30 天消耗与退回趋势、分类素材统计。
- `POST /api/v1/merchant/workspace/onboarding/complete`：完成新手引导。
- **统一素材中心（20）**：
  - `GET /api/v1/merchant/assets`（按类型 `image|video|audio|doc`、关键词筛选）
  - `POST /api/v1/merchant/assets/upload`（Multipart 上传，校验空间与预占，支持本地存储或阿里云 OSS）
  - `GET /api/v1/merchant/assets/{id}/references`（删除前检查被哪些创作/混剪/发布计划引用）
  - `DELETE /api/v1/merchant/assets/{id}`（释放空间并记入空间变动记录）
  - `GET /api/v1/merchant/assets/storage-logs`（占用、上传预占与变动记录）
- **统一任务中心（17）**：
  - `GET /api/v1/merchant/tasks`（按 `app_code`, `status`, 日期, `task_id` 查询）
  - `GET /api/v1/merchant/tasks/{task_id}`（返回任务状态、进度、产物列表、失败原因、关联的原扣款 `charged_points`、累计退回 `refunded_points`、净耗 `net_points`、服务来源与关联流水列表）
  - `POST /api/v1/merchant/tasks/{task_id}/refund-simulate`（开发/验收辅助：可触发部分退回或失败全退，严格校验幂等并联动代理差价冲回）
- **财务中心（19）**：
  - `GET /api/v1/merchant/finance/overview?range=today|7d|30d|custom`（本期消耗、退回、净耗、消耗次数、各业务占比）
  - `GET /api/v1/merchant/finance/ledgers`（按时间、业务号 `task_id`、场景筛选，支持 CSV 导出 `GET /api/v1/merchant/finance/ledgers/export`）
- **帮助中心（21）**：
  - `GET /api/v1/merchant/help/articles`（按模块返回操作指引）

---

## 7. 短视频矩阵接口（`/api/v1/merchant/matrix/...`，需授权 `matrix`）

- `GET /api/v1/merchant/matrix/overview`：账号数、发布素材数、生成任务数、近期发布统计。
- `GET /api/v1/merchant/matrix/models`：返回当前商家可用图片/视频模型清单、支持的分辨率/画幅/时长、`max_ref_images`（如 3 或 0）、实时单价（未定价返回 `priced: false`）。
- **创作对话（文生图 / 文生视频）**：
  - `GET /api/v1/merchant/matrix/conversations` & `GET /api/v1/merchant/matrix/conversations/{id}`
  - `POST /api/v1/merchant/matrix/generations`（需 `X-Idempotency-Key`）：
    - 请求：`{ conversation_id?, mode: "image"|"video", prompt, model_code, aspect_ratio, resolution, duration_sec?, ref_asset_ids: number[] }`
    - 校验：授权/有效期/规格已定价/`len(ref_asset_ids) <= max_ref_images`/余额充足；预扣算力生成 `task_id`；Mock 或百炼完成后产出新资产并可查看。
- **多素材混剪成片**：
  - `GET /api/v1/merchant/matrix/mashups`
  - `POST /api/v1/merchant/matrix/mashups`（需 `X-Idempotency-Key`）：
    - 请求：`{ name, clips: [{ asset_id, media_type: "video"|"image", start_ms?, end_ms?, display_ms?, order }], aspect_ratio: "9:16"|"16:9"|"1:1", bgm_asset_id?, output_count: 1 }`
    - 执行：使用本机 FFmpeg（若样本为占位或无媒体则自动合成标准 MP4 样片），生成完整成片入素材库，不删原片，返回 `task_id` 与成片 `asset_id`。
- **多平台账号绑定与分组**：
  - `GET/POST/DELETE /api/v1/merchant/matrix/account-groups`
  - `GET /api/v1/merchant/matrix/accounts`
  - `POST /api/v1/merchant/matrix/accounts/qr`（模拟/真实扫码绑定，输入 `platform(douyin|kuaishou|channels|xiaohongshu|bilibili)`, `group_id?`, `remark?`）
  - `POST /api/v1/merchant/matrix/accounts/bind-confirm`（确认扫码绑定成功）
  - `PATCH /api/v1/merchant/matrix/accounts/{id}`（改分组/备注）
  - `POST /api/v1/merchant/matrix/accounts/{id}/check`（检测授权状态）
  - `DELETE /api/v1/merchant/matrix/accounts/{id}`（解绑）
- **发布素材管理（与素材中心原文件分离）**：
  - `GET/POST /api/v1/merchant/matrix/publish-item-groups`
  - `GET /api/v1/merchant/matrix/publish-items`（支持 `keyword`, `group_id`, `unused_only=true`）
  - `POST /api/v1/merchant/matrix/publish-items`：
    - 请求：`{ group_id?, media_type: "video"|"image_set", asset_ids: number[], platforms: string[], title, description, hashtags: string[] }`
    - 约束：`title <= 30` 字；话题自动去重；返回各平台话题截断提醒（快手 4、抖音/视频号 5）。
- **立即发布 & 轮流定时发布计划（含快照冻结）**：
  - `POST /api/v1/merchant/matrix/publish/preview`：输入账号/账号组、素材组、`allow_reuse`、排期参数（可选），返回逐账号匹配清单与缺片提示。
  - `POST /api/v1/merchant/matrix/publish/immediate`（需 `X-Idempotency-Key`）：按批次生成逐账号 `publish_records`。
  - `GET /api/v1/merchant/matrix/publish/plans` & `POST /api/v1/merchant/matrix/publish/plans`：
    - 请求：`{ name, schedule_type: "daily"|"weekdays"|"once", weekdays?: number[], time_window_start: "09:00", time_window_end: "21:00", run_at?, daily_target: number, total_target: number, account_select_mode: "accounts"|"group", account_ids?: number[], account_group_id?: number, item_group_id: number, allow_reuse: bool }`
    - 约束：`total_target <= 200`，最多 `20` 个账号；按北京时间均匀轮排（整个计划每日合计 `daily_target` 条）；**保存时必须冻结 `members_snapshot` 与 `items_snapshot`**，后续改动分组或素材不影响原计划剩余排期。
  - `GET /api/v1/merchant/matrix/publish/records`（按 `batch_id`, `account_id`, `status(success|failed|pending_verify|cancelled_before_submit)` 筛选；支持模拟将某条设为 `pending_verify` 以验收“待核对不自动重发”）。

---

## 8. 实景无人直播接口（`/api/v1/merchant/live/...` & `/api/v1/device/live/...`，需授权 `live`）

- `GET /api/v1/merchant/live/overview?range=7d|30d`：场景/音色/语音组/商品/关键词库存、近 7/30 天调用趋势与成功率。
- **场景管理**：
  - `GET/POST/PUT/DELETE /api/v1/merchant/live/scenes` & `POST /api/v1/merchant/live/scenes/{id}/copy`
  - 平台类型枚举：`douyin_normal | douyin_local | douyin_shop | kuaishou_normal | kuaishou_local | channels_normal`
  - 字段：`name, platform_type, enabled, remark, play_mode(sequential|random), group_interval_sec(>=0), script_group_ids[], product_ids[], keyword_group_ids[], ai_reply_enabled, interrupt_mode(natural_pause|after_clip|immediate)`
  - 校验：启用或保存场景时至少关联 1 个话术语音组或 1 个直播商品。
- **直播全局配置**：
  - `GET/PUT /api/v1/merchant/live/config`（基于复用仓库配置升级为按 `merchant_id` 隔离）：
    - 字段：`ai_reply_enabled, voice_spec, store_knowledge, style_prompt, fallback_reply, avoid_keywords[], avoid_match_type(contains|exact), reply_delay_sec, max_reply_chars, preload_next_audio, reply_interrupt_mode`
  - `POST /api/v1/merchant/live/config/ai-polish`（调用百炼/Mock 整理门店知识，按`话术生成`扣算力）。
- **声音与话术**：
  - `GET /api/v1/merchant/live/voices`（内置音色 + 本商家克隆音色）
  - `POST /api/v1/merchant/live/voices/clone`（复用 `BailianClient.enroll_cloned_voice`，按`声音克隆`扣算力）
  - `GET/POST/DELETE /api/v1/merchant/live/audio-clips`（类型：`loop|product|reply`；支持上传或 TTS 合成，按`配音`扣算力）
  - `GET/POST/PUT/DELETE /api/v1/merchant/live/audio-groups`（强校验同组只能包含同一 `clip_type` 的语音，支持组内 `sequential|random`）
- **商品讲解 & 关键词回复**：
  - `GET/POST/PUT/DELETE /api/v1/merchant/live/products`（`position` 商品序号、`title`、`price_text`、`audio_group_id`、`enabled`）
  - `GET/POST/PUT/DELETE /api/v1/merchant/live/keyword-groups`（每组 ≤ 20 个关键词，每词 ≤ 30 字，`match_type(contains|exact)`, `priority`, `replies[]`）
- **回复测试台、智能回复库与 AI 用量**：
  - `POST /api/v1/merchant/live/test-reply`：请求 `{ scene_id, comment_text, nickname? }`；返回 `{ status(blocked|keyword_hit|cache_hit|ai_generated|fallback|ignored), matched_rule?, reply_text, used_llm(bool), cache_hit(bool), billed_points }`。
  - `GET /api/v1/merchant/live/reply-library`（按 `scene_id` 查 `question, answer, source(rule|ai|reuse), call_count, reuse_count`）。
  - `GET /api/v1/merchant/live/ai-usage`（严格分列 `usage_type: script_gen | comment_qa | tts | voice_clone`、模型、来源/场景、用量、本次算力）。
- **安卓实景直播助手协议（`/api/v1/device/live/...`）**：
  - `POST /api/v1/device/live/pair`：设备扫码/输入配对码绑定商家与目标 `scene_id`，返回 `device_token`。
  - `GET /api/v1/device/live/scenes/{scene_id}/bundle`：下发完整离线播放包（话术组序列、音频 URL/时长、商品讲解、关键词规则、插播模式与防抖配置）。
  - `POST /api/v1/device/live/scenes/{scene_id}/comment` & `WS /ws/device/live/{scene_id}?token=<device_token>`：
    - 上行事件：`COMMENT_IN { nickname, content, ts }`、`PLAYBACK_STATE { state, current_clip_id }`、`HEARTBEAT`
    - 下行事件：`REPLY_READY { task_id, kind, text, audio_url, interrupt_mode, cache_hit, priority }`、`CONFIG_UPDATED`、`REMOTE_CONTROL { action: pause|resume|next|stop }`
- **电脑伴侣模式保留路由**：
  - 保留 `/overlay` 9:16 竖屏/绿幕字幕屏，以及电脑端 Webhook 弹幕入口 `POST /api/v1/merchant/live/scenes/{scene_id}/webhook/event`。
