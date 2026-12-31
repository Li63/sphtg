# 来客营销伴侣系统 · 团购与内容设计板块深化契约 v4.0（定死禁改）

> **模块冻结红线**：本契约与实现严禁修改「实景无人直播 / 视频号爆点码 / NFC 碰一碰 / GEO」任何文件、路由、菜单、权限与测试（见 `docs/TEAM_OWNERSHIP.md`）。

---

## 1. 总后台 · 可插拔多平台 AI 模型供应商配置中心（`/api/v1/admin/ai-providers`）

支持平台管理员随时在后台切换任意大模型平台（阿里云百炼 DashScope / 火山方舟即梦 Seedance / 可灵 Kling / OpenAI 兼容中转站 / 本地高清演示引擎），无需改代码。

- `GET /api/v1/admin/ai-providers`（仅 `admin`）：返回按能力域划分的 3 条供应商配置（若未配置自动初始化默认百炼条目）：
  - `capability`: `"video_gen" | "image_gen" | "llm_tts"`
  - 字段：`{ capability, label, provider_type("bailian"|"jimeng"|"kling"|"openai_compat"|"local_demo"), base_url, default_model, api_key_masked, extra_headers: dict, enabled: bool, fallback_to_local_demo: bool, updated_at }`
- `PUT /api/v1/admin/ai-providers/{capability}`（仅 `admin`）：
  - 入参：`{ provider_type, base_url, default_model, api_key?, extra_headers?, enabled, fallback_to_local_demo }`
  - 规则：`api_key` 留空或包含 `****` 时不覆盖已存密钥；返回脱敏后配置对象；记入配置变更日志。
- `POST /api/v1/admin/ai-providers/{capability}/test`（仅 `admin`）：
  - 校验配置完整性（`base_url` 白名单/合法 HTTPS 校验防 SSRF，禁止内网元数据地址）；当 `provider_type == "local_demo"` 直接返回 `{ok: true, mode: "local_demo", message}`；真实外部平台发起轻量受控连通性探测（超时 5s），返回 `{ok: bool, status_code?, latency_ms, message}`，绝不回显明文 `api_key`。

---

## 2. 店铺设计升级（`/api/v1/merchant/shop-design/...`）

- 延续 v3 的 `GET /config`、`PUT /draft`、`POST /publish`、`GET /presets`、`GET /miniapp-package.zip`：
  - `miniapp` 配置新增可选 `tab_bar: [{ pagePath, text }]` 与 `tab_selected_color`；
  - `GET /miniapp-package.zip` 打包 `apps/wechat-miniapp/` 时，除注入 `project.config.json` 与 `config.js` 外，**同步把自定义 `tab_bar` 文字与 `theme.primary_color` 注入 `app.json`**！
  - 新增 `POST /rollback`：将 `draft_schema` 一键恢复为最近一次已发布的 `published_schema`（若未发布返回 400）。
  - 轮播图 `banner.props.items[]` 支持多张图片（每张含 `image_url`, `tag`, `title`, `subtitle`, `link`）。

---

## 3. AI 电商详情页 6 屏结构化商业设计引擎（`/api/v1/merchant/creative/ecom_detail/...`）

- `POST /api/v1/merchant/creative/ecom_detail/creations` 向后兼容既有入参，同时新增结构化字段：
  - `theme_style`: `"luxury_gold" | "food_red" | "fresh_craft" | "tech_blue"`（默认 `"food_red"`）
  - `price_label`: 可选价格标签（如 `"团购价 ¥68"`）
  - `screens`: 可选 1~6 屏结构化数组 `[{ heading, copy, asset_id? }]`（每屏独立标题、卖点文案与可选实拍图 ID）
- 渲染与返回升级：
  - 商业级高清海报排版（彻底移除 `"本地演示"` 占位水印，支持价格角标、分区卡片与多实拍图嵌入）；
  - 当 `spec_key == "set_6_pages"` 时，后端同时产出 **整套 6 屏拼合长图（`result_url`）** 与 **6 张分屏独立高清图（`screen_urls: list[str]`，全部走 `/media/` 授权访问）**，写入统一 `Task.outputs`；
  - 返回 `{ id, task_id, app_code, title, mode, status, charged_points, result_url, screen_urls, created_at }`。
  - 若总后台 `image_gen` 供应商启用了真实外部平台且开启非本地模式，优先调用可插拔图片适配器；在 `dev` 下若 `fallback_to_local_demo=True` 则无缝降级为本地高清商业海报，在 `prod` 下严格按 `fallback_to_local_demo=False` 拦截防无真实模型扣费。

---

## 4. 总后台模板工坊 & 商家端视频生成/剪辑直通团购

- **总后台模板库（`/api/v1/admin/templates`）**：
  - 补齐 `PUT /api/v1/admin/templates/{id}` 完整编辑（含 `title, category, style, system_prompt, sample_script, variables_schema, model_code, aspect_ratio, duration_sec, enabled, tags`）；
  - 新增 `GET /api/v1/admin/templates/export`：返回全部（或按 `app_code` 筛选）模板的完整 JSON 数组供备份/迁移；
  - 新增 `POST /api/v1/admin/templates/{id}/preview-prompt`：接收 `{ variables: dict }`，返回服务端实际渲染后的提示词预览（仅 `admin` 可用，用于自测提示词模板效果）。
- **视频生成与剪辑 → 团购发布打通**：
  - `POST /api/v1/merchant/creative/{app_code}/creations` 产出的视频自动在 `outputs[0]` 返回 `asset_id` 与 `url`，并扩展创作返回字段增加 `asset_id: int | None`，方便商家在「视频生成」或「视频剪辑」结果行点击「一键挂载团购发布」直接调用 `POST /api/v1/merchant/group-buy/publish-tasks`！
  - `POST /api/v1/merchant/matrix/mashups` 支持可选 `bgm_style: "none"|"upbeat"|"warm"|"cinematic"` 与 `subtitle_preset: "modern"|"warm"|"tech_blue"`（向后兼容旧入参），混剪成片记录返回 `asset_id` 支持直通团购发布。
  - 修复 `creative_media.py` 中配音调速/音量 FFmpeg 失败吞异常的问题：真实或非预期异常必须抛出并触发 `fail_task` 全额退回预扣算力。
