# 来客营销伴侣系统 · 视频号团购闭环与 6 大用户端核心能力契约 v3.0（定死禁改）

> 延续 v1/v2 的统一响应信封 `{code, message, request_id, data}`、多租户隔离、密钥脱敏与算力/现金分账铁律。

---

## 1. 店铺设计（小程序可视化装修 + 源码包导出）

### 1.1 商家端装修管理（`/api/v1/merchant/shop-design/...`，需授权 `group_buy`）
- `GET /config`：返回当前商家的店铺装修草稿与发布态：
  ```json
  {
    "merchant_id": 1,
    "shop_name": "拾光咖啡",
    "theme": { "primary_color": "#e11d48", "bg_color": "#f6f7f9", "preset": "food_red" },
    "miniapp": { "app_id": "", "api_base_url": "http://127.0.0.1:8000", "nav_title": "拾光咖啡团购" },
    "draft_schema": { "components": [...], "tab_bar": [...] },
    "published_schema": { "components": [...], "tab_bar": [...] },
    "published_at": "2026-12-31T10:00:00+08:00",
    "version": 1
  }
  ```
- `PUT /draft`：保存装修草稿（`shop_name, theme, miniapp, draft_schema`），不覆盖线上已发布版。
- `POST /publish`：将 `draft_schema`（或请求体传入的 schema）发布为 `published_schema`，版本号 +1，更新 `published_at`，顾客端 H5 与微信小程序立即生效。
- `GET /presets`：返回 4 套内置行业装修方案模板（餐饮美食暖红 / 轻奢咖啡暖金 / 家装门窗商务蓝 / 丽人养生清新绿），每套含完整 `theme` 与 `components` 积木数组。
- `GET /miniapp-package.zip`（非 JSON 信封，直接返回 `application/zip` 文件流）：
  - 基于仓库 `apps/wechat-miniapp/` 完整原生微信小程序源码目录，动态注入当前商家的 `app_id`（若空则填入占位 `wx_replace_with_your_appid`）、`merchant_id`、`api_base_url`、`shop_name`，打包返回 `laike-miniapp-merchant-{id}.zip` 供商家直接下载并用微信开发者工具上传。

### 1.2 顾客端 / 微信小程序公开聚合接口（`/api/v1/customer/shop/{merchant_id}`，免商家登录）
- 返回该商家已发布的完整店铺渲染数据包：
  - `merchant_id, shop_name, theme, miniapp, schema`（`published_schema` 若未发布则回退默认方案）
  - `stores[]`（启用门店列表，含地址/电话/营业时间/坐标）
  - `products[]`（在售团购商品，含 `cover_image_url` 与 `detail_images[]`）
  - `coupons[]`（可领取优惠券活动）
  - `campaigns[]`（进行中的秒杀/拼团/满减/积分商品）
  - `booking_forms[]`（有效到店预约表单）
  - `reviews[]`（精选好评晒单）
- `GET /api/v1/customer/shop/{merchant_id}/products/{product_id}`：返回单个团购套餐的完整详情（含 `detail_images[]`、`stores[]`、`usage_rules`、库存与价格）。

---

## 2. 高德地图真实接入 + 商家电话提取 + 腾讯广告标准数据包导出

### 2.1 商家配置三字段升级（`/api/v1/merchant/settings/maps`）
- 支持每个商家独立保存：
  - `provider`: `"amap" | "tencent"`
  - `browser_key`（高德 Web端 JS API Key，回显脱敏 `browser_key_masked`）
  - `browser_security_code`（高德 Web端安全密钥 `securityJsCode`，回显脱敏 `browser_security_code_masked`）
  - `server_key`（高德 Web服务 REST API Key，回显脱敏 `server_key_masked`）
- 新增 `GET /api/v1/merchant/map-leads/sdk-config`（需商家登录且授权 `map_leads`）：
  - 仅向已登录的本商家返回加载前端高德地图 JS API 必需的 `provider`、`browser_key`、`browser_security_code` 与 `has_server_key: bool`（**绝不下发 `server_key` 给浏览器**！）。

### 2.2 真实高德 POI v5 检索与电话清洗（`/api/v1/merchant/map-leads/...`）
- `POST /search-pois`：
  - 入参：`{ location?: str, city?: str, shape: "circle"|"rect"|"polygon"|"keyword", center_lng?: float, center_lat?: float, radius_m?: int, polygon?: str, industry?: str, keyword?: str, page?: int, max_pages?: int }`
  - 行为：
    - 若当前商家已配置高德 `server_key`，**真实调用高德 Web 服务 API**：
      - 先按需调用 `/v3/geocode/geo` 将 `location` 地名解析为经纬度（若未传 `center_lng/lat`）；
      - `shape == "circle"` 调用 `https://restapi.amap.com/v5/place/around`（强制携带 `show_fields=business`，`radius` 默认 3000m）；
      - `shape in ("polygon", "rect")` 调用 `https://restapi.amap.com/v5/place/polygon`（强制携带 `show_fields=business`，自动确保首尾坐标闭合）；
      - `shape == "keyword"` 调用 `https://restapi.amap.com/v5/place/text`（强制携带 `show_fields=business`）；
      - 支持翻页采集 `max_pages`（1~4 页，每页最多 25 条，最多 100 条/次），解析每条 POI 的 `business.tel`，智能拆分为：
        - `raw_tel`: 原始电话串
        - `mobiles`: 清洗后的标准 11 位大陆手机号数组（去 `+86`/空格/横杠，匹配 `^1[3-9]\d{9}$`）
        - `landlines`: 座机/400 号码数组
      - 返回 `{ mode: "amap_live", center: {lng, lat}, total_pois, valid_mobile_count, excluded_opt_out_count, items: [{ poi_id, name, industry, address, city, district, distance_m, lng, lat, raw_tel, mobiles, landlines }] }`。
    - 若当前商家尚未配置 `server_key`，或测试环境显式禁用外网时，优雅回退 `mode: "demo"` 并返回清晰提示与演示数据（含模拟手机号以便离线体验）。
- `POST /phone-packs`（升级）：
  - 支持直接从地图搜索结果一键建包：`{ name, source_desc, phones?: list[str], pois?: list[dict], count?: int }`；
  - 后端自动清洗去重为 11 位标准手机号、精准剔除本商家 CRM 中 `marketing_opt_out=True` 的手机号，落库保存清洗后有效手机号列表，返回 `id, name, count, excluded_opt_out_count, mobiles_preview`。
- `GET /phone-packs/{pack_id}/export?format=tencent_md5|tencent_sha256|tencent_zip|csv`（直接返回文件下载流）：
  - `tencent_md5`：UTF-8 无 BOM 纯文本 `.txt`，每行一个 **32 位小写 MD5**（对应腾讯广告 DMP `HASH_MOBILE_PHONE` 标准，无表头）；
  - `tencent_sha256`：UTF-8 无 BOM 纯文本 `.txt`，每行一个 **64 位小写 SHA256**（对应腾讯广告 DMP `SHA256_MOBILE_PHONE` 标准，无表头）；
  - `tencent_zip`：`.zip` 压缩包，内含 `tencent_hash_mobile_md5.txt`、`tencent_sha256_mobile.txt` 及 `腾讯广告DMP上传指南.txt`；
  - `csv`：带 UTF-8 BOM 的商家与手机号明细 `.csv`（含名称、地址、清洗后手机号、座机、归属包）。
- `POST /phone-packs/{pack_id}/push-to-moments`：
  - 将清洗好的手机号数据包**一键同步推送到 `09 朋友圈广告 → 人群管理`**，创建一条 `Audience`（标注 `user_id_type: "SHA256_MOBILE_PHONE"`, `source_pack_id`, `valid_mobile_count`, `excluded_opt_out_count`），可直接用于创建朋友圈广告投放计划！

---

## 3. 视频生成（总后台保密内置提示词 + 模板中心）

- 扩展现有 `CreativeTemplate` 模型（向后兼容 `shop_review | short_drama | ecom_detail`，并新增 `video_gen` 类型）：
  - 新增字段：`system_prompt: str`（总后台内置保密提示词，含变量槽位如 `{store_name}`, `{product_title}`, `{price}`, `{selling_points}`）、`variables_schema: list[dict]`（用户需填字段定义，如 `[{key, label, placeholder, required}]`）、`model_code: str`、`aspect_ratio: str`、`cover_url: str`、`tags: list[str]`。
  - **严格保密规则**：总后台 `/api/v1/admin/templates` 可读写 `system_prompt` 并新增 `POST /api/v1/admin/templates/batch-import`（支持 JSON 数组批量导入模板）；**商家端所有模板查询与创作返回接口一律不返回 `system_prompt` 原文**！
  - 商家端 `/api/v1/merchant/creative/video_gen/templates` & `POST /api/v1/merchant/creative/video_gen/creations`（需授权 `matrix` 或 `shop_review` 或 `group_buy`）：接收 `{ mode, template_id, title, variables: dict, prompt?, duration_sec, aspect_ratio, ref_asset_ids }`，服务端用 `variables` 渲染 `system_prompt` 驱动生成任务，产出可播放视频，并支持一键挂载到团购发布！

---

## 4. AI 电商详情页 → 团购商品绑定 & 团购链路断点收口

- **AI 详情页回写团购商品**：
  - `group_buy_products` 表增加 `cover_image_url: str`、`detail_images: list[str]`（JSON，默认 `[]`）；
  - 新增 `POST /api/v1/merchant/group-buy/products/{product_id}/bind-detail-images`（接收 `{ cover_image_url?, detail_images: list[str] }`），在「AI 电商详情页」出图后一键设为团购商品详情图，店铺预览与微信小程序商品页立即呈现！
- **团购链路 3 处断点顺手清零**：
  - 顾客查单/退单身份一致（`#04` 回归修复）：下单时同时记住 `customer_id` 与 `customer_phone` 归属，用原 `customer_id` 或访客 Cookie 均可正常查单与申请退款；
  - 团购订单查询支持分页与 `refund_status=refunding` 筛选（`#07`），超 20 单也能一键定位处理待退款单；
  - 预约日期统一按北京时间（`Asia/Shanghai`）计算，并新增 `POST /api/v1/merchant/group-buy/members/{member_id}/issue-code` 供商家端向老客发码/查看一次性凭证，彻底打通会员积分兑换闭环（`#16`）。
