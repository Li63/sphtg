# 抖音来客概览接口观察

此文只记录公开脚本和已登录页面的非敏感统计结构。没有保存 Cookie、请求头或登录资料。

## 已登录页面观察（2026-11-02）

- 概览使用 `insight/overview`、`insight/flow-overview`、`insight/flow-table`、`insight/product-table`、`insight/account-table` 五个 POST 请求。
- 日期在请求体中以字符串毫秒值传入。2026-10-26 至 2026-11-01 的值为 `startTimeMs="1792944000000"`、`endTimeMs="1793548799999"`，按北京时间包含结束日全天。
- 近 7 天 `item_play_pv=112`、`item_play_uv=83`，页面为 `112(83)`；`item_play_finish_5s=17`、`item_play_finish_5s_rate=0.1518`，页面为 `17`、`15.18%`；`item_play_finish=4`、`item_play_finish_rate=0.0357`，页面为 `4`、`3.57%`。
- `flowChannelTable` 中 `channel="item"` 的短视频行：`exposure_uv=112`、`click_uv=17`、`ctr=0.1518`，对应页面的 `112`、`17`、`15.18%`。
- 未登录直接请求 `/life/gate/v1/account/detail` 时，HTTP 仍为 200，但 JSON 包含 `status_code=4000100` 和空 `data`。因此主体权限校验必须检查业务状态与数据体，不能仅检查 HTTP 状态。
- 已登录主体详情同样返回 HTTP 200，`status_code=0`；`data.account_id` 和 `data.group_id` 均与概览 URL 的 `groupid` 一致。绑定校验同时核对这两个身份字段。
- 已登录后打开 `https://life.douyin.com/` 会跳转到当前所选公司的官方页面，URL 带 `groupid`。页头“切换公司”可列出多个主体；确认切换后，同域页面的 `groupid` 随之变化。根路径的默认跳转仅提供当前所选候选，不能证明账号只关联一家商家。首次绑定从官方页面读取当前候选，再以主体详情和概览统计请求验证访问权限；客户端无需填写商家 ID。
- 日期输入是只读的 `input[placeholder="开始时间 ～ 结束时间"]`。双月日历的每个月使用 `.leads-date-view`，其中 `.leads-date-nav` 显示月份，`.leads-date-grid` 包含日期格；可选本月格带 `.leads-date-grid-in`，禁用格带 `.leads-date-disabled`。月份前后导航分别位于 `.leads-date-nav-prev` 和 `.leads-date-nav-next`。
- 已在官方 UI 自定义选取 2026-10-24 至 2026-11-01，短视频播放次数从 112 变为 126，5 秒完播人数从 17 变为 21；五个 POST 请求使用选中日期的毫秒时间戳。
- 当前主体的“抖音账号 全部”控件点击后没有显示可选账号，因此无法用该主体核实单账号请求。服务端仅在官方账号列表响应完整、选中 ID 属于该列表，且五个统计请求体都含对应 `douyinUIDs` 时展示该筛选结果。

## 公开前端脚本观察

官方页面公开配置中的 `leads_analysis` 轻应用版本为 `1.0.0.2937`。其 [概览页脚本](https://lf-leads-fe-scm.bytecdn.com/obj/leads-fe-scm/leads-life-analysis-pc/static/js/async/home/page.573d2e9d.js) 显示：

- 上述五个 `insight` 请求都使用请求体 `{startTimeMs, endTimeMs, douyinUIDs}`。账号未筛选时，`douyinUIDs` 为 `undefined`；选中账号时，值来自 `insightDouyinAccountIds`。
- [账号选择组件](https://lf-leads-fe-scm.bytecdn.com/obj/leads-fe-scm/leads-life-analysis-pc/static/js/async/589.d8d43613.js) 使用 `douyinUID` 作为选项值、`douyinNickname` 作为名称。选择“全部”时回调传入 `undefined`；选中特定账号时传入 ID 数组。
- [账号列表逻辑](https://lf-leads-fe-scm.bytecdn.com/obj/leads-fe-scm/leads-life-analysis-pc/static/js/async/3539.b907e462.js) 请求 `common/account`，请求体包括字符串形式的 `page`、`size`（200）和 `keyword`；响应读取 `relations` 与 `total`。这些字段尚未在目标主体的已登录响应中验证。

公开脚本和截图的渠道列文字分别出现“3 秒完播”和“5 秒完播”。实际页面显示及其响应优先于静态脚本推断。目标主体的账号列表及单账号筛选请求仍未观察到；无法验证时服务端返回明确区块错误。
