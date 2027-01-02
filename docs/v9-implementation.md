# v9 体验与功能闭环实施记录

以用户给定的五项验收标准为设计依据，保留当前 Vue / FastAPI 架构和既有样式。

- [x] 混剪：整段视频默认值、实际时长截断、成片预览与发布入口；以真实短视频验证输出。
- [x] 扫码：使用纯 Python 标准 QR 编码生成白底 SVG，兼容旧响应字段；展示刷新与演示状态。
- [x] 商品：按基础信息、价格库存、图片、门店分组；隐藏原生文件控件，提供拖放上传及素材弹窗。
- [x] 顾客闭环：补齐幂等演示营销数据、实际领券、预约记录、会员操作；同步小程序接口和图片地址，模拟器使用本地状态交互。
- [x] 小程序接入：新增受授权保护的 verify 接口；离线明确标识格式校验，在线以 stable_token 检查；配置、同步版本和首次打包形成三步流程。
- [x] 验收：新增 v9 后端与前端行为测试，运行全量 pytest、Node 单元测试和 Vue/Vite build，检查冻结文件及 H5 冻结片段基线。

约束：不提交、不推送、不重启既有服务、不调用真实付费服务。已有工作区改动保留。本轮冻结文件 SHA-256 基线位于 `.review/v9-baseline/frozen.json`。

## 实现文件

- 混剪与二维码：`apps/api-server/app/matrix_media.py`、`matrix_publish.py`、`apps/api-server/pyproject.toml`、`apps/web-portal/src/views/merchant/MatrixView.vue`。`matrix.py` 原有可空 `end_ms` 输入直接兼容，时长规则集中在 `Clip.prepare`。
- 商品上传：`apps/web-portal/src/views/merchant/GroupBuyView.vue`，单张主图、多张详情图、拖放上传与素材网格弹窗。
- 营销及顾客链路：`apps/api-server/app/group_buy.py`、`group_buy_members.py`、`apps/web-portal/src/views/customer/CustomerH5View.vue` 的团购部分。优惠券持久化、幂等领取、登录时迁移到会员、重新登录即时刷新；预约回执查询。
- 小程序：`apps/wechat-miniapp/utils/api.js` 和 `pages/index`、`menu`、`mine`、`product`、`booking`、`member` 的 JS/WXML。相对图片地址、访客会话、分店商品购物车、库存、预约与会员操作对齐；`pages/orders` 已检查，无须改动。
- 装修接入和模拟器：`apps/api-server/app/shop_design.py`、`apps/web-portal/src/views/merchant/ShopDesignView.vue`。测试联通、发布版本、统一前端包；4 Tab 与会员/订单/商品预览交互。
- 回归：新增 `apps/api-server/tests/test_v9_mashup_qr_miniapp.py`、`apps/web-portal/tests/v9-experience.test.mjs`；调整 `test_v5_commercial_miniapp_templates.py` 使用实际种子记录 ID 和金额，避免新增档位后硬编码失效。

## 最终验证（2027-01-01）

| 检查 | 命令或方法 | 结果 |
| --- | --- | --- |
| 后端全量 | 在 `apps/api-server` 执行 `.venv/Scripts/python.exe -m pytest -q --basetemp=.pytest_tmp_v9` | 609 passed，0 failed，0 warnings，181.40 秒 |
| 前端全量单元测试 | 在 `apps/web-portal` 执行 `node --test tests/*.test.mjs` | 41 passed，0 failed |
| 前端构建 | `npm.cmd run build`（vue-tsc + Vite） | 通过，0 warnings，0 errors |
| 冻结范围 | `.review/v9-check-frozen.py` | 2773 文件哈希不变，H5 的 4 组冻结片段逐字不变 |
| 浏览器验收 | 独立 5189/8189 端口及测试数据库副本 | 商品真实上传预览、三步接入离线提示、模拟储值余额变化、H5 实际领券/商品详情/加购、SVG 二维码正常渲染 |

微信在线凭据校验使用模拟 HTTP 响应验证成功及错误分支，未使用真实微信凭据。现有矩阵发布和扫码提供方仍为演示模式，界面已明确标注。模拟器操作仅改变预览状态，不产生支付。
