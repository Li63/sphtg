# 桌面首篇发布状态卡

更新时间：2026-10-28 11:24（北京时间）

| 项目 | 当前事实 |
| --- | --- |
| 闭环 | **完成**：线上派发 → macOS 0.2.26 手动开始批次并领取记录 5963 → 桌面填写 → 搜狐号单次收稿 → 服务端审计对账。目标为租户 3「企来客科技」、账号 286「财源广进客满满」、文章 3054《2026西安 AI 搜索优化是什么？》。 |
| 收稿凭证 | [搜狐公开文章](https://www.sohu.com/a/1093705511_122646526)，平台 ID `1093705511_122646526`；用户在内容管理列表看到“已发布”，主 Agent 只读核对公开页的标题、作者和 2026-10-28 09:52 发布时间。 |
| 记录与去重 | 记录 5963 已为 `success`，平台 ID、URL、`published_at=2026-10-28 09:52:00` 持久化；文章 3054 为 `published`。同租户/文章/账号/平台记录数 1，同租户/平台/平台 ID 记录数 1；没有重复最终提交。原 `final_submit_started_at=09:52:01.135` 和桌面事件保留；人工审计事件 ID 35。 |
| 安全边界 | 首次尝试在最终检查点前拦截；用户单独授权同一记录第二次尝试。第二次有一次人工最终按钮点击和最终检查点。平台确认收稿后仅对账，未重领、重发或新建同组合记录。后续不可对该组合再次提交。 |
| 真实 dry-run | 09:19:40 通过，run `9207804b-c360-4ef9-a321-a1b422f9e05c`；目标账号、文章、内容及配置摘要一致，`opened_editor=1`、`checkpoint_requested=0`。脱敏报告 SHA-256 `5e475705a6e17eabd4e36499a50d4dab693dc4b148cbdf9c56fc7196a9c27378`。 |
| 线上版本 | 单个 geo-server 进程，来源提交 `801b51566151134c61bfb5717a01607ee0a7d3e3`，公网版本接口通过；轻量包 SHA-256 `91d651f9b3fe96d919208eeed4eaf9071f675f59f3cd10792d671143f5d796f6`。正常 macOS 内部包版本 `0.2.26`。 |
| 验证 | `go test ./...`、portal `npm run build`、凭证表单测试 3/3、真 MySQL 人工凭证集成测试、发布包离线桌面门禁 5/5 和 CGO 预检均通过。`contracts/audit_boundaries.py` 因此工作树缺少被忽略的 `selfmedia-service`、`metric-runner` 本地伴随服务而未通过，不代表接口测试失败。 |
| 运行环境 | 共享 Docker 运行环境空闲；MySQL 测试容器已停止且测试数据保留。正常 0.2.26 macOS 客户端仍在运行。 |

下一步：首篇闭环无需再次操作平台。若继续扩平台或放量，应另开独立工作树和新验收目标；Windows 正式包与 24 小时后的放量不属于此次首篇验收。

- 接口约定：[desktop-first-publish-contract.md](desktop-first-publish-contract.md)
- 过程记录：[desktop-first-publish-status-history.md](desktop-first-publish-status-history.md)
- 脱敏 dry-run：[sohu-desktop-dry-run-refresh-20261028.md](acceptance/sohu-desktop-dry-run-refresh-20261028.md)
- 收稿与对账报告：[sohu-first-publish-receipt-20261028.md](acceptance/sohu-first-publish-receipt-20261028.md)，SHA-256 `6324642d104eb7bd48f53d198f510f203714c945ee9c5276bffebc643f5af4cf`
