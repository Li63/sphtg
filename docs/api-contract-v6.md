# 来客营销伴侣系统 · v6 商业视觉画廊、一键追爆、老板工作台、视频矩阵与团购 POI 挂载接口契约

> 版本：v6.0（2026-12-31）  
> 适用范围：
> 1. 图片/视频模板 3:4 视觉封面画廊与公共案例展示（`/showcase/...`）；
> 2. 一键追爆（内置 5 套专家提示词 + 商家业务上下文 + 平台大模型爆款拆解与数字人口播转写）；
> 3. 老板级商家工作台（全量经营指标 + 5 步经营导航状态 + 最近动态）；
> 4. 视频矩阵整合与全站一键发布（含账号浏览器登录态 Cookie 管理与 RPA 模拟发布框架预留）；
> 5. 视频号团购 POI 挂载地址深度重做（分类管理、统计卡、CSV 导出、小程序挂载链接、外部视频号视频链接挂载）。
>
> **冻结红线（严禁触碰）**：实景无人直播（`live*.py` / `live_studio/**`）、视频号爆点码（`store_qr.py` 及 `customer_public.py` 中 `store-qr` 段）、NFC 碰一碰（`nfc*.py` 及 `customer_public.py` 中 `nfc` 段）、GEO（`geo*.py` / `services/geo-system/**`）。

---

## 1. 公共模板案例画廊与静态展示路由（`/showcase`）

### 1.1 静态资源挂载（`main.py`）
- 挂载只读静态目录 `/showcase` → `apps/api-server/showcase/`（若目录不存在自动创建），免登录可公开读取（仅允许展示模板封面图、真实 API 演示案例图和演示短视频，绝不存放任何商家私有素材或敏感配置）。
- `CreativeTemplate` 扩展（平滑 `ALTER TABLE` 迁移，不删库）：
  - 既有 `cover_url: str` 字段保持不变；
  - 新增 `sample_video_url: str = ""`（视频类模板的真实案例短视频预览地址，如 `/showcase/cases/shop_review_demo.mp4`）。
- 新增公开/商家端精选真实案例接口：`GET /api/v1/merchant/creative/showcase`（或挂在 `creative_catalog.py`，需已登录商家角色）：
  - 返回 `{"items": [{id, app_code, category, title, media_type, cover_url, media_url, prompt_hint, provider_label}]}`，读取 `apps/api-server/showcase/manifest.json`（若无则返回内置默认清单），让商家在「图片生成」「视频生成」页面顶部直接浏览真实百炼 API 生成的 6 大类标杆案例（支持一键看原图 / 播放样片 / 做同款）。
- 模板 `cover_url` 自动补全：在 `creative_catalog.seed(db)`（新增 `CatalogSeed` version 4）时，为所有 `cover_url == ""` 的模板自动按行业/分类映射绑定 `/showcase/covers/{slug}.jpg`（确保全部 108 套模板在前端画廊都有精美 3:4 竖版封面图，绝无空白卡片）。

---

## 2. 一键追爆（内置专家提示词 + 平台大模型爆款拆解与数字人口播转写）（`viral_clone.py` / `ai_inference.py`）

### 2.1 数据模型扩展（平滑 `ALTER TABLE` 迁移 `viral_clone_studios`）
新增字段（均带默认值，向后兼容旧库）：
- `prompt_template_key: str = "boss_ip"`（内置专家提示词键）
- `merchant_industry: str = ""`（商家所属行业，如 餐饮/门窗/美业）
- `merchant_store_name: str = ""`（门店名称）
- `merchant_product: str = ""`（主推产品/服务）
- `merchant_selling_points: str = ""`（核心卖点/优惠）
- `target_audience: str = ""`（目标客户群）
- `analysis_json: dict = {}`（大模型拆解报告：`{hook_3s, structure_steps[], emotion_rhythm, conversion_points[], rewrite_strategy}`）

### 2.2 内置专家提示词列表接口
- `GET /api/v1/merchant/viral-clone/prompt-templates`（需 `viral_clone` 授权）
- 返回内置 5 套爆款拆解转写专家模板（仅返回 `key`, `name`, `scene`, `style_tag`, `desc`，**不暴露 `system_prompt` 原文**）：
  1. `boss_ip`：老板 IP 真诚口播（第一人称行业干货 + 避坑信任背书）
  2. `pain_contrast`：实体痛点强反差（前 3 秒扎心痛点 + 实景对比反转）
  3. `local_review`：同城探店种草（进店体验感 + 套餐性价比 + 到店引导）
  4. `high_ticket_edu`：高客单专业科普（门窗/装修/医美/大健康专业信任逼单）
  5. `promo_flash`：活动大促限时逼单（强利益钩子 + 限时福利 + 评论区/团购引导）

### 2.3 链接解析与视频文案提取增强（`POST /api/v1/merchant/viral-clone/studios/{id}/extract`）
- 兼容原有 3 种模式（`manual` / `douyin_url` / `asset`），同时支持在 `source_mode == "douyin_url"` 时：
  - 若 `source_url` 中本身包含抖音/小红书/视频号分享口令文本（如 `3.58 复制打开抖音，看看【xxx】... https://v.douyin.com/...`），自动提取其中的中文标题/描述主题作为提取线索（绝不绕过反爬/验证码，不发起 SSRF 内网请求）；
  - 演示模式保留原有离线平滑兜底行为以兼容既有测试；当无法直接抓取远程字幕时，在返回中附带 `extract_tip` 明确引导用户可上传视频/音频文件或补充口播原稿。

### 2.4 平台大模型爆款拆解 + 按商家情况转写（升级 `POST /api/v1/merchant/viral-clone/studios/{id}/enhance`）
- 保持原有路径 `/enhance` 兼容全部旧测试，同时支持消费商家填写的 `prompt_template_key`、`merchant_industry`、`merchant_store_name`、`merchant_product`、`merchant_selling_points`、`target_audience`；
- 若总后台 `ai_providers` 已配置可用在线文本大模型（优先 `llm_tts` 通道的百炼 `qwen-plus` / `qwen-flash` 或 OpenAI 兼容 `/chat/completions`，超时 25 秒），调用真实大模型结合内置专家提示词输出严格 JSON：`analysis_json`（黄金 3 秒钩子、分段节奏、情绪转化点、转写策略）+ 适配数字人对口型的 `enhanced_text`（自然口语、带停顿断句、无舞台旁白符号）+ `publish_title` + `publish_topics`；
- 若在离线/测试环境或大模型调用失败且允许 `fallback_to_local_demo`，使用结构化本地爆款分析与深度结合商家业务参数的口播改写引擎（同时保留违规词脱敏替换与字数控制），确保 100% 输出完整 `analysis_json`、`enhanced_text`、`publish_title`、`publish_topics`。

---

## 3. 老板级商家工作台（`overview.py`）

### 3.1 升级 `GET /api/v1/merchant/workspace`（完全向后兼容原有全部字段）
在现有返回基础上追加 `boss_dashboard` 聚合对象：
```json
{
  "boss_dashboard": {
    "total_charged_points": "120.00",
    "total_refunded_points": "10.00",
    "total_net_points": "110.00",
    "month_net_points": "45.00",
    "days_remaining": 365,
    "storage_usage_pct": 12.5,
    "matrix_account_count": 3,
    "matrix_cookie_ready_count": 1,
    "matrix_publish_count": 6,
    "group_buy_product_count": 4,
    "group_buy_order_count": 12,
    "group_buy_verified_count": 5,
    "group_buy_poi_count": 2,
    "recent_tasks": [
      {"task_id": "...", "app_code": "...", "title": "...", "status": "completed", "charged_points": "6.00", "created_at": "..."}
    ],
    "recent_publishes": [
      {"id": 1, "platform": "channels", "account_name": "...", "title": "...", "status": "success", "created_at": "..."}
    ],
    "action_checklist": [
      {"key": "shop_design", "title": "搭建并发布团购小程序", "done": true, "metric": "已发布 v2", "path": "/merchant/shop-design"},
      {"key": "group_buy_products", "title": "上架团购套餐与 POI 挂载", "done": true, "metric": "2 个在售套餐 · 1 个 POI", "path": "/merchant/group-buy"},
      {"key": "content_assets", "title": "生成爆款图文或短视频素材", "done": false, "metric": "素材库 3 个文件", "path": "/merchant/video-gen"},
      {"key": "matrix_accounts", "title": "绑定自媒体账号与登录态", "done": true, "metric": "已绑 2 个账号", "path": "/merchant/matrix"},
      {"key": "quick_publish", "title": "一键发布成片引流获客", "done": false, "metric": "累计发布 0 次", "path": "/merchant/matrix"}
    ]
  }
}
```

---

## 4. 视频矩阵整合 + 账号浏览器登录态 Cookie 管理 + 全站一键发布（`matrix.py` / `matrix_models.py` / `matrix_publish.py`）

### 4.1 账号表平滑扩展（`ALTER TABLE matrix_accounts`）
在 `matrix_accounts` 表新增（不影响既有字段与测试）：
- `auth_mode: str = "demo"`（`"demo" | "browser_cookie"`）
- `browser_profile_name: str = ""`（后台默认浏览器 Profile 标识，预留）
- `cookie_blob: str = ""`（加密/脱敏保存的平台登录 Cookie JSON/Netscape 文本；**接口严禁返回明文 Cookie**）
- `cookie_updated_at: str | None = None`
- `cookie_status: str = "unbound"`（`"unbound" | "saved" | "expired"`）

账号接口回显扩展：
- 返回 `auth_mode`、`browser_profile_name`、`cookie_status`、`cookie_updated_at`、`has_cookie: bool`（绝不返回 `cookie_blob` 明文）。
- 新增接口：`PUT /api/v1/merchant/matrix/accounts/{account_id}/browser-session`（需 `matrix` 授权）：
  - 请求体：`{"auth_mode": "browser_cookie", "browser_profile_name": "default_chrome", "cookie_text": "...", "clear_cookie": false}`
  - 校验归属当前商家；若 `clear_cookie=true` 清空并置 `cookie_status="unbound"`；若传入非空 `cookie_text` 则落库保存、置 `cookie_status="saved"`、`cookie_updated_at=stamp()`，返回脱敏账号视图。
- 新增接口：`DELETE /api/v1/merchant/matrix/accounts/{account_id}`（若无进行中排期任务则停用/移除，或支持启停）。

### 4.2 全站统一「一键发布」接口（`POST /api/v1/merchant/matrix/publish/quick`）
- 需 `matrix` 授权，强制要求 `X-Idempotency-Key`（加入 `main.REQUIRED`）；
- 请求体：
```json
{
  "asset_id": 12,
  "title": "周末双人手冲下午茶来啦",
  "description": "点击左下角直达小程序下单，未消费随时退",
  "hashtags": ["同城探店", "视频号团购"],
  "account_ids": [1, 2],
  "publish_mode": "demo",
  "poi_id": 1,
  "product_id": 1,
  "external_video_url": ""
}
```
- 规则与行为：
  - 校验 `asset_id` 属于当前商家且 `media_type == "video"`（自动写入一条对应的 `PublishItem` 与 `PublishRecord` 批次，复用现有矩阵发布记录与资产引用体系，不破坏原有 `publish/immediate`）；
  - 校验全部 `account_ids`（1~20 个）归属当前商家且 `status == "active"`；
  - `publish_mode`: `"demo"`（默认立即模拟发布成功）或 `"browser_rpa"`（预留：检查账号 `has_cookie`，若已存 Cookie 则入队状态记为 `queued_browser_rpa`，未存则给出明确提示「请先为该账号保存浏览器登录态 Cookie」，**本阶段不实际拉起外部浏览器调试**）；
  - 若传入 `poi_id`，校验归属当前商家并把 `poi_name`、`poi_link`、`miniapp_path` 写入每条 `PublishRecord.payload_json`；
  - 返回 `{"batch_id", "publish_mode", "total_accounts", "success_count", "queued_count", "records": [...]}`。

---

## 5. 视频号团购 POI 挂载地址深度重做（严格对标图 4 / 图 5）（`group_buy_content.py`）

### 5.1 POI 分类表 + POI 表平滑升级（`ALTER TABLE group_buy_pois`）
- 新增表 `group_buy_poi_categories`：`id, merchant_id, name, sort_order, enabled, created_at`（同商家唯一 `name`）；
- 扩展 `group_buy_pois`（平滑 `ALTER TABLE` 迁移，不删库）：
  - `category_id: int | None`
  - `cover_image_url: str = ""`
  - `description: str = ""`（说明）
  - `remark: str = ""`（备注）
  - `sort_order: int = 0`（排序）
  - `enabled: bool = True`（状态：已启用 / 已停用）
  - `miniapp_path: str = ""`（可选：直达本店小程序商品/首页路径，如 `pages/product/product?id=1`）
  - `product_id: int | None = None`（可选：关联的团购商品 ID）
  - `updated_at: str = ""`
- `poi_link` 校验放宽合法挂载格式：允许 `https://`、`http://`、`weixin://` 或小程序内部路径 `pages/...`（与图 5 “填写平台提供的 POI 或小程序挂载链接”完全一致！）。

### 5.2 POI 挂载地址与分类完整 CRUD + 统计 + 导出 CSV
- `GET /api/v1/merchant/group-buy/pois`：
  - 支持筛选参数 `store_id`、`category`、`category_id`、`enabled`（`"true"|"false"|""`）、`keyword`；
  - 在分页响应中附带顶部 4 张统计卡汇总 `summary`: `{"total": N, "enabled": N, "disabled": N, "updated_today": N}`（兼容原有 `items` / `total` 分页结构）。
- `POST /api/v1/merchant/group-buy/pois`、`PUT /api/v1/merchant/group-buy/pois/{id}`、`DELETE /api/v1/merchant/group-buy/pois/{id}`；
- `GET /api/v1/merchant/group-buy/pois/export-csv`（需员工 `export` 权限）：导出带 UTF-8 BOM 的 CSV 文件（挂载名称、挂载分类、挂载链接、小程序路径、说明、状态、更新时间）；
- `GET/POST/PUT/DELETE /api/v1/merchant/group-buy/poi-categories`：挂载分类管理。

### 5.3 视频号团购发布/挂载任务支持填写「微信视频号视频链接」（`PublishTask` 平滑升级）
- `group_buy_publish_tasks` 平滑新增列：
  - `video_url: str = ""`（外部已发布的微信视频号视频链接或分享链接，支持 `http(s)://` 或 `weixin://`）
  - `mount_mode: str = "platform_video"`（`"platform_video"` 选平台内成片发布挂载 | `"external_video_link"` 填已有微信视频号视频链接挂载 POI 与小程序）
  - `asset_id` 保持兼容（外键列在 SQLite 允许为 `NULL` 或外部链接模式下可为空；若现有表 `asset_id` 建表时是 `NOT NULL`，则在 `group_buy_content` 迁移中兼容处理或建表/写入时对外部链接模式安全处理——**具体方式由后端通过检查 SQLite 列 nullable 决定，确保既有表升级零报错！**）。
- `POST /api/v1/merchant/group-buy/publish-tasks`：
  - 兼容原有通过 `asset_id` / `video_id` / `video_task_id` 挂载；
  - **新增支持**仅传 `video_url`（校验合法 `http(s)://` 或 `weixin://` 链接）+ `poi_id`（必须 `enabled == True`）+ 可选 `product_id` + `title`，登记该视频号视频的门店 POI + 小程序团购商品挂载记录！
