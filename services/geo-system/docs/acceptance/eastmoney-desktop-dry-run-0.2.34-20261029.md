# 东方财富桌面 0.2.34 目标文章 dry-run 验收报告

- 验收时间：2026-10-29 16:23:46–16:23:53 CST
- 环境：线上 GEO `https://geo.shanxiqilaike.com`；服务端来源 `aafe4512d48122a8146177acdf58681952661ab6`
- 目标：租户 3，东方财富账号 298「科技指南」，已审核文章 3931《2026年10月西安 GEO 优化是什么意思》；AI 生成内容声明为 `true`
- 运行 ID：`3d43e9fd-96c2-4203-9a0b-b9f7e593b66d`
- 桌面输入快照 SHA-256：`dd32f8c22e318ebb6ce771f308fcbaf53f89ff3df5a1e04fec3c276621dfaa44`
- 客户端：macOS Apple Silicon 验收模拟包 `0.2.34`；来源 `9d4db939d827b99a248bce9873b9822b80d862e5`；DMG SHA-256 `4d62bd43bd116ae4487e1fa24460fdc7ee699bb4975575bf55d0f8e79acacbb1`

## 实测与安全边界

线上 `desktop_publish_dry_runs` 的确切运行记录为 `status=passed`、`platform_post_id=dry-run`、`opened_editor=1`、`checkpoint_requested=0`，完成时间为 2026-10-29 16:23:53 CST。记录中的 `expires_at=2026-10-29 16:53:46 CST` 是本次运行的完成期限；通过证据另按完成时间起 12 小时有效，且须持续匹配同账号、同文章、同内容与配置摘要。客户端在真实东方财富后台完成编辑器填表和提交前检查，但这不是平台收稿凭证。验收模拟包关闭正式发布队列，未请求最终提交检查点，也未点击发布；平台编辑器可能自动保存草稿。

验收后只读查询未发现租户 3、账号 298、文章 3931 的 `publish_records` 或 `selfmedia_acceptance_attempts`。原候选 3298 在百家号账号 221 有 `unknown`、已进入最终提交的记录 3732，租户「全部去重」正确阻断再次使用；候选 5760 含正文图片，在 sidecar 打开浏览器前安全停止，run `6e317c44-9356-490d-97b6-d42ba0ea8d1c` 为 `failed`、`opened_editor=0`、`checkpoint_requested=0`。两者都不能作为本次通过证据。

本报告只证明东方财富目标文章的桌面填表 dry-run，不表示文章正文已获公开发布批准，也不表示平台自动最终提交已获批准。正文含待核实的行业表述。首次真实提交前须核对文章原文、账号身份、重复发布证据及确切记录，配置**新建指定记录**的单条灰度，并取得该记录的单次用户授权。结果不明时保持 `unknown`，不得自动重试。

本报告不含 Cookie、正文、浏览器资料、平台截图或敏感配置。
