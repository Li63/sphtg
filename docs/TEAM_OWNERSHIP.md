# 团队分工与模块冻结约定

本项目采用双人协同开发模式，明确划分各自负责的业务板块，避免并发修改造成代码冲突。

---

## 一、另一位开发者负责的 4 个板块（本侧冻结，严禁修改）

以下 4 个板块已全权交由另一位开发者继续开发与维护；**本侧（我方及 AI 助手）后续不再修改这些板块的任何代码、配置与页面**：

### 1. 实景无人直播
- **后端核心**：
  - `apps/api-server/app/live.py`
  - `apps/api-server/app/live_device.py`
  - `apps/api-server/app/live_models.py`
  - `apps/api-server/app/live_service.py`
  - `apps/api-server/app/live_studio/`（整个目录）
- **前端页面**：
  - `apps/web-portal/src/views/merchant/LiveStudioView.vue`
- **客户端与浏览器插件**：
  - `apps/android-live-helper/`（整个目录）
  - `apps/pc-live-extension/`（整个目录）
  - `apps/api-server/requirements-live-pc.txt`
- **对应测试**：
  - `apps/api-server/tests/test_live_p0.py`
  - `apps/api-server/tests/test_live_studio_legacy.py`
  - `apps/api-server/tests/test_review_live.py`

### 2. 视频号爆点码（视频号爆店码）
- **后端核心**：
  - `apps/api-server/app/store_qr.py`
  - `apps/api-server/app/customer_public.py` 中 `store-qr` 相关顾客端接口
- **前端页面**：
  - `apps/web-portal/src/views/merchant/StoreQrView.vue`
  - `apps/web-portal/src/views/customer/CustomerH5View.vue` 中 `/c/store-qr/:qrCode` 相关逻辑

### 3. NFC 碰一碰
- **后端核心**：
  - `apps/api-server/app/nfc.py`
  - `apps/api-server/app/nfc_models.py`
  - `apps/api-server/app/customer_public.py` 中 `nfc` 相关顾客端接口
- **前端页面**：
  - `apps/web-portal/src/views/merchant/NfcView.vue`
  - `apps/web-portal/src/views/customer/CustomerH5View.vue` 中 `/c/nfc/:tagCode` 相关逻辑

### 4. GEO（GEO 优化系统 & GEO 城市分站）
- **独立 GEO 源码与启动脚本**：
  - `services/geo-system/`（整个目录）
  - `start-geo-docker.bat`
- **后端核心**：
  - `apps/api-server/app/geo.py`
  - `apps/api-server/app/geo_bridge.py`
  - `apps/api-server/app/geo_embed.py`
  - `apps/api-server/app/geo_models.py`
- **前端页面**：
  - `apps/web-portal/src/views/merchant/GeoBridgeView.vue`
  - `apps/web-portal/src/views/merchant/GeoCityView.vue`
- **对应测试**：
  - `apps/api-server/tests/test_review_geo.py`
  - `apps/api-server/tests/test_pkg3_pkg4_growth_geo.py` 中 GEO 相关用例

---

## 二、本侧继续开发的其余板块

- **平台与渠道底座**：总后台（5 页）、贴牌代理 / 普通代理端（5 页）、账号/权限/算力计费/公共中心（素材、任务、财务、商家配置、帮助中心）
- **本地团购与小程序**：视频号团购（含顾客端 `/c/group-buy/:merchantId`）、店铺装修（`shop_design` / `ShopDesignView.vue`）、微信小程序（`apps/wechat-miniapp/`）
- **AI 内容创作矩阵**：短视频矩阵、AI 数字人克隆、一键追爆、AI 探店视频 / 短剧带货 / 电商详情页（模板库与生成）、AI 视频生成（`VideoGenView.vue`）
- **获客与广告**：CRM 客户线索、高德地图获客（`amap.py` / `map_leads.py` / `map_phones.py`）、朋友圈广告

---

## 三、公共文件协作原则

双方都可能涉及少量公共入口文件（例如 `apps/api-server/app/main.py`、`apps/api-server/app/identity.py`、`apps/api-server/app/customer_public.py`、`apps/web-portal/src/router/index.ts`、`apps/web-portal/src/layouts/ConsoleLayout.vue`、`apps/web-portal/src/views/customer/CustomerH5View.vue`）：
1. 双方仅在自己负责板块对应的代码块内增改，严禁改动或删除对方板块的路由、菜单项、权限项或接口。
2. 建议各自基于 `main` 拉取独立开发分支（如 `feat/live-qr-nfc-geo` 与 `feat/main-platform`），拉取最新 `main` 后再提 PR / 合并，降低冲突风险。
