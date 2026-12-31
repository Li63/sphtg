# 来客营销伴侣系统 · v5 商业级团购小程序与内容模板中心接口契约

> 版本：v5.0（2026-12-31）  
> 适用范围：总后台平台系统设置、麦当劳/肯德基级 4 Tab 团购小程序（双模式接入 + 微信支付脱敏配置 + 购物车合并下单 + 我的个人中心）、图片生成（产品图/宣传图/AI 电商详情页）与视频生成（AI 探店视频/AI 短剧带货）分类模板引擎、以及 v4 终审剩余 5 项小边界清零。
>
> **冻结红线（严禁触碰）**：实景无人直播（`live*.py` / `live_studio/**`）、视频号爆点码（`store_qr.py` 及 `customer_public.py` 中 `store-qr` 段）、NFC 碰一碰（`nfc*.py` 及 `customer_public.py` 中 `nfc` 段）、GEO（`geo*.py` / `services/geo-system/**`）。

---

## 1. 总后台「平台系统设置」中心（`app/platform_settings.py`）

统一管理平台级基础设施与公共能力，商家端零配置即可继承使用。所有密钥字段落库保存、接口只返回脱敏掩码（`****` + 末 4 位）；更新时若密钥字段为空、未传或包含 `****` 则保留原值。

### 1.1 读取平台系统设置（总后台）
- `GET /api/v1/admin/system-settings`（仅 `admin` 可访问）
- 响应 `data`：
```json
{
  "site": {
    "site_name": "来客营销伴侣",
    "logo_url": "",
    "icp_number": "",
    "api_base_url": "http://127.0.0.1:8000",
    "allow_self_register": false,
    "low_credit_alert_points": "50.00"
  },
  "storage": {
    "mode": "local",
    "oss_endpoint": "",
    "oss_bucket": "",
    "oss_access_key_id": "",
    "oss_access_key_secret_masked": "",
    "oss_public_domain": "",
    "cors_tip": "若开启阿里云 OSS，请在 Bucket 权限管理 -> 跨域设置中放行 GET/POST/PUT/HEAD 及本平台 HTTPS 域名"
  },
  "public_miniapp": {
    "enabled": true,
    "name": "来客同城团购（平台公共版）",
    "app_id": "",
    "app_secret_masked": "",
    "qr_code_url": "",
    "entry_path_template": "pages/index/index?merchant_id={merchant_id}"
  },
  "tencent_ad": {
    "enabled": false,
    "client_id": "",
    "client_secret_masked": "",
    "callback_url": ""
  },
  "updated_at": "2026-12-31T14:50:00+08:00"
}
```

### 1.2 更新平台系统设置（总后台）
- `PUT /api/v1/admin/system-settings`（仅 `admin` 可访问）
- 请求体支持局部或整体更新 `site`、`storage`、`public_miniapp`、`tencent_ad`：
  - `site.api_base_url`：必须为合法 `http://` 或 `https://` 且无 query/fragment/空白，自动去除末尾 `/`；
  - `storage.mode`：仅允许 `"local"` 或 `"oss"`；为 `"oss"` 时若传入 `oss_access_key_secret`（非空且不含 `****`）则更新；`oss_endpoint` / `oss_public_domain` 校验合法 URL（允许空字符串表示待填）；
  - `public_miniapp.entry_path_template`：默认 `"pages/index/index?merchant_id={merchant_id}"`，不允许含控制字符；
  - `public_miniapp.qr_code_url`、`site.logo_url`：允许空字符串、`/media/...` 或 `http(s)://...`；
  - `tencent_ad.callback_url`：允许空字符串或合法 `http(s)://...`。
- 响应 `data`：与 `GET /api/v1/admin/system-settings` 结构一致（绝不回传明文 Secret）。

### 1.3 商家端读取平台公共下发配置（只读、零密钥）
- `GET /api/v1/merchant/shop-design/platform-defaults`（需 `group_buy` 授权）
- 响应 `data`（**绝对禁止包含任何 `secret` / `key`**）：
```json
{
  "site_name": "来客营销伴侣",
  "api_base_url": "http://127.0.0.1:8000",
  "storage_mode": "local",
  "public_miniapp": {
    "enabled": true,
    "name": "来客同城团购（平台公共版）",
    "app_id": "",
    "qr_code_url": "",
    "entry_path": "pages/index/index?merchant_id=1",
    "h5_preview_path": "/#/c/group-buy/1"
  }
}
```

---

## 2. 麦当劳 / 肯德基级 4 Tab 团购小程序与双模式接入（`shop_design.py` / `shop_package.py` / `group_buy_sales.py` / `group_buy_members.py`）

### 2.1 `tab_bar` 白名单收紧（修复 v4 终审边界 #5）
- 后端 `TabItem.pagePath` 严格只允许以下 4 个真实 Tab 页面：
  - `"pages/index/index"`（首页）
  - `"pages/menu/menu"`（点单 / 选购）
  - `"pages/orders/orders"`（订单 / 券码）
  - `"pages/mine/mine"`（我的）
- **移除** `"pages/product/product"`（详情页严禁作为 Tab），同时旧数据如果存有 `"pages/booking/booking"` 或 `"pages/member/member"`，在读取/迁移时自动平滑兼容或映射到新 4 Tab 默认值（`首页 / 选购 / 订单 / 我的`），但新保存/发布严格执行 4 页白名单（2~4 项，无重复）。

### 2.2 商家端双模式小程序与微信支付配置（扩展 `ShopDesign.miniapp`）
- `GET /api/v1/merchant/shop-design/config`、`PUT /api/v1/merchant/shop-design/draft`、`POST /api/v1/merchant/shop-design/publish` 中的 `miniapp` 扩展字段：
  - `access_mode`: `"platform_public" | "merchant_own"`（默认 `"platform_public"`）
  - `app_id`: `str`（模式 B 自有小程序 AppID）
  - `app_secret`: 写入字段（可选，模式 B 用于微信登录/动态太阳码；空值或含 `****` 保留原值；**接口回显只返回 `app_secret_masked` 且绝不回传明文**）
  - `qr_code_url`: `str`（商家自有小程序码图片，支持站内 `/media/...` 或 `http(s)://...`；若为 `/media/...` 需校验资产归属并自动记录引用）
  - `logo_url`: `str`（小程序店铺 Logo，允许空、`/media/...` 或 `http(s)://...`）
  - `default_avatar_url`: `str`（顾客默认头像，允许空、`/media/...` 或 `http(s)://...`）
  - `api_base_url`: `str`（默认继承总后台 `site.api_base_url`，允许覆盖）
  - `nav_title`: `str`
  - `tab_bar`: 2~4 个上述 4 Tab 白名单项
  - `tab_selected_color`: `#RRGGBB`
  - `wechat_pay`: 对象（可选，收款资金直达商家普通微信支付商户号，不走平台二清）：
    - `enabled`: `bool`（默认 `false`）
    - `mchid`: `str`（商户号）
    - `cert_serial_no`: `str`（API 证书序列号）
    - `api_v3_key`（写入）/ `api_v3_key_masked`（回显，绝不返回明文）
    - `private_key`（写入）/ `private_key_masked`（回显，绝不返回明文；提示“已配置”或 `****`）
- **安全铁律**：
  - `GET /api/v1/merchant/shop-design/config`、`/draft`、`/publish`、`/rollback` 回显的 `miniapp` 必须经过脱敏序列化（绝不吐出 `app_secret`、`wechat_pay.api_v3_key`、`wechat_pay.private_key` 明文）；
  - `GET /api/v1/customer/shop/{merchant_id}` 公开接口仅返回公开安全的 `miniapp` 子集（`access_mode`, `app_id`, `qr_code_url`, `logo_url`, `default_avatar_url`, `nav_title`, `api_base_url`, `tab_bar`, `tab_selected_color`, `public_entry_path`），绝不含任何密钥与 `wechat_pay` 凭据；
  - `GET /api/v1/merchant/shop-design/miniapp-package.zip` 与新增的 `GET /api/v1/merchant/shop-design/config-js`（`text/javascript` 附件下载 `config.js`）**绝不包含 `app_secret` 与 `wechat_pay` 任何字段**，并自动优先使用总后台配置的 `api_base_url`（若商家未自定义覆盖）以及对应 `access_mode` 的 `app_id`；
  - 员工权限 `_staff_access` 对 `/api/v1/merchant/shop-design/config-js` 与 `/miniapp-package.zip` 一致要求 `export` 权限。

### 2.3 公开店铺与顾客个人中心聚合（`GET /api/v1/customer/shop/{merchant_id}`）
在原有字段基础上新增返回（完全向后兼容已有字段）：
- `categories`: `[{id, name, sort_order}]`（商家团购商品分类，供麦当劳式左侧分类栏使用）
- `recharge_packages`: `[{id, pay_fen, gift_fen, rules_desc}]`（启用的储值档位，供「我的 → 余额充值」使用）
- `points_items`: `[{id, campaign_id, title, points, stock}]`（启用的积分兑换好礼，供「我的 → 积分兑礼」使用）
- `member_levels`: `[{id, name, required_growth, discount_rate, perks_desc}]`（会员等级阶梯，供「我的」成长进度条使用）
- `payment_mode`: `"mock"`（演示期模拟支付标识）

### 2.4 多商品购物车合并结算（`POST /api/v1/customer/group-buy/cart-checkout`）
- 必需 `X-Idempotency-Key`（加入 `main.REQUIRED`），受 `group_buy_sales.check_mock_payment()` 生产环境保护（`customer_public.identify` 与端点内双重校验）；
- 请求体：
```json
{
  "merchant_id": 1,
  "store_id": 1,
  "items": [
    { "product_id": 1, "quantity": 2 },
    { "product_id": 2, "quantity": 1 }
  ],
  "customer_name": "小周",
  "customer_phone": "13800000001",
  "promoter_code": ""
}
```
- 规则：
  - `items` 长度 `1..20`，同一 `product_id` 自动合并或校验无重复（推荐拒绝重复 `product_id` 或合并数量后校验总库存），单品 `quantity` `1..100`；
  - 同一事务内严格校验所有商品归属该 `merchant_id`、`status == "on_sale"`、适用所选门店、库存足够并原子扣减；任一商品失败整单回滚；
  - 复用 `purchase` 逻辑生成每项对应订单与唯一 128-bit 核销券码 `voucher_code`、记现金账、计算分销佣金；
- 响应 `data`：
```json
{
  "merchant_id": 1,
  "total_amount_fen": 19800,
  "total_quantity": 3,
  "payment_mode": "mock",
  "orders": [ { "...order_view..." } ]
}
```
- `customer_public.check_replay` 与 `receipt_slot` 同步支持 `/cart-checkout` 重放安全校验。

### 2.5 顾客端「我的」个人中心会话与自助储值（安全、免手输内部 ID）
为让麦当劳级小程序「我的」Tab 真正能看余额、看积分、看会员码、去储值、去兑礼且不越权泄漏他人隐私：
- `POST /api/v1/customer/group-buy/member/identify`（公开接口，受 `laike_visitor` Cookie 会话绑定）：
  - 请求体：`{"merchant_id": 1, "phone": "13800000001", "nickname": "可选昵称"}`
  - 行为：
    - 校验 `merchant_id` 具备 `group_buy` 授权与合法手机号（`^1\d{10}$` 或 6~20 位数字）；
    - 在演示环境（`demo_mode()` / `demo_environment()`）：若该商家下已存在该手机号会员，允许绑定到当前 `laike_visitor` 访客会话（若不存在则自助注册为新会员，初始 0 余额 100 新人积分与最低等级）；生产环境仅允许已通过会员码核验或新建会员，绝不直接凭手机号暴露存量高余额账户的 `member_code`；
    - 返回当前顾客的个人中心视图（含 `member_id`, `nickname`, `phone_masked`, `member_code`, `level_name`, `next_level_name`, `next_level_growth`, `growth_value`, `balance_fen`, `points`, `coupon_count`, `coupons[]`, `recharge_packages[]`, `points_items[]`）。
- `POST /api/v1/customer/group-buy/recharge`（必需 `X-Idempotency-Key`，受 `check_mock_payment()` 生产环境保护）：
  - 请求体：`{"merchant_id": 1, "member_id": 1, "member_code": "...", "phone": "13800000001", "package_id": 1}`
  - 校验 `member_id + phone + member_code` 与 `check_redeem` 同级强校验，校验 `package_id` 属于该商家且 `enabled == True`，原子增加 `balance_fen += pay_fen + gift_fen`、写 `BalanceLog` 和现金流账目，返回最新 `balance_fen` 与 `log`。

---

## 3. 「图片生成」与「视频生成」分类模板引擎（`creative_catalog.py` / `creative.py` / `creative_presets.py` / `core.py` / `billing.py`）

### 3.1 应用码与授权兼容（保持 15 项主 `CATALOG` 数量不变）
- 扩展 `CreativeApp = Literal["shop_review", "short_drama", "ecom_detail", "video_gen", "product_image", "promo_image"]`；
- `core.py` 新增 `IMAGE_GEN_GRANTS = frozenset({"ecom_detail", "group_buy", "matrix"})`，`CREATIVE_APPS` 加入 `"product_image"`, `"promo_image"`；`check_app` 中 `app_code in {"product_image", "promo_image"}` 校验 `IMAGE_GEN_GRANTS & grants`（代理+商家双层交集，与 `video_gen` 完全对称）；
- `identity.bootstrap` 在 `apps` 表中自动确保存在 `product_image`（产品图生成）与 `promo_image`（宣传图生成）两行（不改变 `identity.CATALOG` 原有 15 项）；
- `billing.seed_catalog` 新增两项计费规格：
  - `("product_image", "image", "single_image", "商业产品图生成", "image", "6.00", 12)`
  - `("promo_image", "image", "single_image", "营销宣传图生成", "image", "6.00", 12)`

### 3.2 行业保密提示词种子库（`CatalogSeed` version 3，不覆盖存量模板）
- `product_image`（产品图）：预置 ≥ 12 套行业模板（餐饮美食、咖啡茶饮、烘焙甜品、美妆护肤、数码3C、门窗家居、服饰鞋包、茶叶礼盒、生鲜果蔬、宠物用品、母婴玩具、花艺绿植），每套自带保密 `system_prompt` 与极简 `variables_schema`（`product_name` 商品名、`selling_points` 核心卖点、`scene_style` 拍摄场景风格）。
- `promo_image`（宣传图）：预置 ≥ 12 套行业模板（团购大促主图、开业酬宾海报、新品上市横幅、会员储值活动、节假日促销、下午茶套餐宣传、门窗量尺邀约、美业新人体验、亲子周末活动、健身体验课、酒店特惠房、小程序轮播横图），每套自带保密 `system_prompt` 与极简 `variables_schema`（`headline` 宣传主题、`product_name` 主推商品、`offer_text` 活动/价格卖点、`store_name` 门店名称）。
- `shop_review`（AI 探店视频）与 `short_drama`（AI 短剧带货）：
  - 在 `CatalogSeed` version 3 中，为 `shop_review` 补充 ≥ 12 套带完整保密 `system_prompt`（第一人称进店实拍种草引流分镜指令）与极简 `variables_schema`（`store_name`、`product_title`、`price`、`selling_points`）的行业模板；
  - 为 `short_drama` 补充 ≥ 12 套带完整保密 `system_prompt`（前 3 秒强冲突/反转剧情 + 自然植入产品卖点逼单分镜指令）与极简 `variables_schema`（`product_title`、`pain_point` 痛点/冲突场景、`selling_points` 核心反转卖点、`price` 团购价）的行业模板；
  - **同时回填存量空 `system_prompt` 的旧种子模板**，确保商家在 `shop_review` 和 `short_drama` 中任意选一套都能正常表单化一键生成。

### 3.3 图片生成与视频生成统一渲染逻辑（`creative.py`）
- `product_image` / `promo_image`：
  - 使用规格 `single_image`（quantity=1），支持 `aspect_ratio`（`1:1` / `9:16` / `16:9`，默认 `1:1` 或模板值）；
  - 模板模式下通过 `render_prompt(body.variables, template, prompt=body.prompt, title=body.title)` 安全拼接保密 `system_prompt`；
  - 调用 `ai_providers.runtime_config(db, user.merchant, app_code, "image_gen", demo=demo)`：在线模式调用 `ai_inference.generate_image`（失败时按 `demo and fallback_to_local_demo` 兜底）；本地演示模式用 `creative_media` 生成无水印商业高清图（按 `aspect_ratio` 输出 1080×1080 / 1080×1620 / 1620×1080 高清 PNG）。
- `shop_review` / `short_drama`：
  - 当选择带有 `system_prompt` 的模板时，允许只填 `variables` 而不必填自由 `prompt`，由 `render_prompt` 渲染；
  - 接入 `ai_providers.runtime_config(db, user.merchant, app_code, "video_gen", demo=demo)`：若总后台已配置真实在线视频模型则走 `ai_inference.generate_video`（失败时按 `demo and fallback_to_local_demo` 回落本地演示视频），否则走 `creative_media.video` 生成真实可播放 MP4。
- **商家端模板列表接口绝不返回 `system_prompt`**，严格保持平台提示词资产保密。

---

## 4. 清零 v4 第 2 轮终审剩余 5 项小边界

1. **边界 #1（敏感头扩展脱敏与历史清洗）**：
   - `ai_providers.py` 敏感头正则扩展为 `session|cookie|cred|secret|token|key|auth|pass|sign|bearer`（忽略大小写）；
   - `PUT /api/v1/admin/ai-providers/{capability}` 与 `_public` 均按此规则脱敏；
   - `ai_providers.initialize(db)` 启动迁移时，对 `idempotency_receipts` 中涉及 `/api/v1/admin/ai-providers` 的历史回执载荷做一次原地脱敏清洗（不删有效业务记录，仅把命中敏感头的值替换为 `"****"`）。
2. **边界 #2（FFmpeg 严格校验 WAV 音频帧）**：
   - `ai_inference.wav_sample_rate(content)` 在 `wave.open` 基础检查通过后，追加调用本机 FFmpeg / `matrix_media.probe` 解码探针校验：必须包含 `"audio"` 流且解码时长 `duration > 0`（且 `ffmpeg -v error -f wav -i <tmp> -f null -` 退出码为 0），拦截损坏扩展头 WAV 并抛 `ValueError`，从而确保任务失败并全额退还算力。
3. **边界 #3（创作记录持久化关联 `product_id` 防串绑）**：
   - `creative.CreateIn` 新增可选字段 `product_id: Id | None = None`；
   - 若传入 `product_id`，后端校验该商品归属当前商家且 `status == "on_sale"`（下架商品禁止关联），并将其持久化进 `Creation.request_json["product_id"]`；
   - `creative.details(row, task)` 返回 `"product_id": row.request_json.get("product_id")`，供前端「一键挂团购/发布视频」弹窗精准回绑，不再串号。
4. **边界 #4（模板导入兼容纯数组与 `{items: [...]}`，上限 1000 条）**：
   - `POST /api/v1/admin/templates/batch-import` 同时兼容两种 JSON 格式：
     - 纯数组 `[ {...}, {...} ]`
     - 包装对象 `{ "items": [...], "exported_at"?: "...", "count"?: N }`
   - 单批上限放宽至 `1000` 条；若传入空数组 `[]` 或空 `{items: []}`（无 `exported_at`）返回清晰中文提示（`40001`：“导入列表为空，请至少包含 1 条模板”）；若带 `exported_at` 且 `count == 0` 优雅返回 `{count: 0, imported_count: 0, items: []}`。
5. **边界 #5（`tab_bar` 白名单锁死 4 个真实 Tab 页）**：
   - 见第 2.1 节：`pages/index/index`, `pages/menu/menu`, `pages/orders/orders`, `pages/mine/mine`，严禁把 `pages/product/product` 设为 Tab。
