---
trigger: always_on
---

# 模块冻结红线（双人协同分工）

本项目为双人协同开发，以下 **4 个板块**由另一位开发者全权负责开发与维护，**严禁修改、重构、格式化或删除**其相关代码、配置、页面与测试（除非用户在当前对话中明确下达“解冻/允许修改”指令）：

1. **实景无人直播**：
   - `apps/api-server/app/live.py`、`live_device.py`、`live_models.py`、`live_service.py`、`apps/api-server/app/live_studio/**`
   - `apps/web-portal/src/views/merchant/LiveStudioView.vue`
   - `apps/android-live-helper/**`、`apps/pc-live-extension/**`
   - `apps/api-server/tests/test_live_p0.py`、`test_live_studio_legacy.py`、`test_review_live.py`
2. **视频号爆点码（视频号爆店码）**：
   - `apps/api-server/app/store_qr.py`
   - `apps/web-portal/src/views/merchant/StoreQrView.vue`
   - `apps/api-server/app/customer_public.py` 与 `apps/web-portal/src/views/customer/CustomerH5View.vue` 中 `store-qr` 相关代码段
3. **NFC 碰一碰**：
   - `apps/api-server/app/nfc.py`、`nfc_models.py`
   - `apps/web-portal/src/views/merchant/NfcView.vue`
   - `apps/api-server/app/customer_public.py` 与 `apps/web-portal/src/views/customer/CustomerH5View.vue` 中 `nfc` 相关代码段
4. **GEO（GEO 优化系统 & GEO 城市分站）**：
   - `services/geo-system/**`、`start-geo-docker.bat`
   - `apps/api-server/app/geo.py`、`geo_bridge.py`、`geo_embed.py`、`geo_models.py`
   - `apps/web-portal/src/views/merchant/GeoBridgeView.vue`、`GeoCityView.vue`
   - `apps/api-server/tests/test_review_geo.py` 及 `test_pkg3_pkg4_growth_geo.py` 中 GEO 相关用例

## 公共文件约束
在修改 `apps/api-server/app/main.py`、`identity.py`、`customer_public.py`、`apps/web-portal/src/router/index.ts`、`ConsoleLayout.vue`、`CustomerH5View.vue` 等公共入口文件时，只允许改动本侧负责的其余板块代码，不得触碰上述 4 个板块的路由、菜单、权限定义或实现。详细分工清单见 `docs/TEAM_OWNERSHIP.md`。
