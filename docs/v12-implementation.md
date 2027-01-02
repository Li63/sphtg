# v12 验收记录

2027-01-01。以 `.review/v12-baseline` 为本轮基准，保留工作区历史改动。

## 六项改动

1. **手机地图导航**：演示门店幂等补坐标、商家编辑与地址解析；小程序统一 `wx.openLocation`（scale 16），失败 / 无坐标可复制地址；H5 提供高德、腾讯、百度地图链接和复制地址。
2. **追爆公开解析**：移动 Safari 请求头；增强抖音、小红书、快手、B 站公开结构提取；限制页 / 资源下载失败保留主题并返回 200 和中文提示，流程可继续。
3. **追爆工作台**：大卡片上传、切换记录清理旧状态、处理中禁止切换 / 重复操作、加载失败保留内容并显示重试、成片交接忙碌保护；复用已有 ASR、拆解、图文画布、PNG 入库与发布功能并参加回归。
4. **模型选择器**：过滤 cleanup / upscale 工具、同供应商旧默认通道去重、短名 / 家族 / 压缩时长字段；当前模型卡片与弹窗，支持搜索、家族 / 通道筛选、默认标识、响应式布局和键盘操作。
5. **三段混剪**：可选片头、必选多段片中、可选片尾；视频 / 图片选择、排序、移除、整段 / 裁切 / 展示时长；按三段顺序提交，保留预览、下载和发布。
6. **团购操作优化**：核销码一键填入并匹配门店，成功刷新列表和统计；商品编辑滚动与状态条；门店坐标就绪度；顾客订单刷新、券码复制、退款状态，修复退款与刷新并发导致的过期券码恢复。

## 产品及测试文件清单

| 范围 | 本轮修改 / 新增文件（相对对应目录） |
| --- | --- |
| `apps/api-server/app/` 修改 | `ai_channels.py`、`group_buy.py`、`media_parser.py`、`viral_clone.py` |
| `apps/api-server/tests/` 新增 | `test_v12_polish_parser_models.py` |
| `apps/web-portal/src/` 新增 | `components/ModelPickerModal.vue`、`utils/storeNavigation.ts` |
| `apps/web-portal/src/views/customer/` 修改 | `CustomerH5View.vue`（仅团购相关） |
| `apps/web-portal/src/views/merchant/` 修改 | `GroupBuyView.vue`、`ImageGenView.vue`、`MatrixView.vue`、`VideoGenView.vue`、`ViralCloneView.vue` |
| `apps/web-portal/tests/` 新增 / 修改 | 新增 `v12-polish.test.mjs`；调整 `v8-ux.test.mjs` 加载实际导航工具，保留原断言 |
| `apps/wechat-miniapp/utils/` 新增 | `navigation.js` |
| `apps/wechat-miniapp/pages/` 修改 | `index/index.js`、`mine/mine.js`、`booking/booking.js`、`booking/booking.wxml`、`product/product.js`、`product/product.wxml` |

`creative.py` 的现有模型接口已调用公共模型目录，本轮无需额外修改。文档包含本记录及 `docs/superpowers/plans/2027-01-01-v12.md`。`.review/v12-*` 为基线、隔离 Mock 预览、操作脚本、截图、测试日志及冻结校验辅助文件。

## 自动化结果

| 检查 | 结果 |
| --- | --- |
| 后端（在 `apps/api-server`）：`.venv/Scripts/python.exe -m pytest -q --basetemp=.pytest_tmp_v12` | **712 passed，0 failed，0 warnings**；198.97 秒 |
| 前端（在 `apps/web-portal`）：`node --test tests/*.test.mjs` | **72 passed，0 failed，0 skipped**；未输出 warnings |
| `npm.cmd run build`（vue-tsc + Vite） | **成功，0 build errors，未输出 warnings**；1682 modules |
| 冻结校验 | **2783 个冻结文件及 H5 的 4 组 store-qr / nfc 代码段均无变化** |

新增后端用例覆盖 UA、抖音 / B 站 / 小红书 / 快手公开解析、403 / 429 / 风控页降级、模型过滤去重与显示字段、演示坐标幂等保护。新增前端 13 个用例覆盖模型筛选、三段组装、核销和编辑、地图链接、小程序导航、真实候选与演示坐标保护、状态清理、加载失败、退款并发两种完成顺序、面板焦点进入与恢复。

日志：`.review/v12-frontend-tests.log`、`.review/v12-build.log`。冻结结果：`.review/v12-frozen-verification.json`；可用 `.review/v12-check-frozen.py` 复核。

## 浏览器检查与边界

使用 5198 隔离 Mock 预览实际 Vue 组件，走查团购 8 个 Tab、商品编辑、核销快捷操作、视频 / 图片模型弹窗、三段混剪实际请求顺序、H5 地图与无坐标提示、追爆上传区域。已检查页面未记录 UI 错误；390px 布局未见横向溢出。截图：`.review/v12-model-picker.png`、`.review/v12-mobile-navigation.png`、`.review/v12-mobile-models.png`。

最后补验导航键盘焦点时 ego-browser 连接中断，该浏览器补验未完成；对应自动化测试已经通过。未进行真机地图唤起或真实付费外部服务联调；公开解析、ASR / 生成 / 发布等外部能力使用 Mock 验证，不将模拟结果视为线上执行结果。

未提交、未推送、未重启 8000 / 5173；未引入 GPL 代码或硬编码真实密钥。
