# 桌面五平台放量状态卡

更新时间：2026-10-30 09:18（北京时间）

## 0.2.41 macOS 验收包与会话恢复（09:18）

由干净提交 `f01566f8bc3c13228ebb4b19994959b8f7dc5095` 构建 macOS arm64 只填表验收 DMG。完整预打包门禁 5/5、sidecar／内置 Chrome 自检、DMG CRC、应用深度签名均通过；SHA-256 `8a447ba9664c869ab170c1ec0f9545ed016ffde6a0f9614a80d9f4fed9e7d364`。包及来源清单在 `/Users/mac/.codex/artifacts/geo-desktop-archive/0.2.41-20261030/`。已安装至 `/Applications/媒体矩阵-模拟任务.app`，旧 0.2.40 备份为 `/Applications/媒体矩阵-模拟任务.app.backup-0.2.40-20261030`；安装后的版本与深度签名通过，设备会话已恢复租户 3 账号列表，正式发布队列关闭。**0.2.41 尚未运行真实 dry-run。**先前给 0.2.40 的短时 Chrome 窗口因安全修复与打包已结束；下次运行前重新确认窗口时间。

## 0.2.40 复测前安全复核与 0.2.41 修复（09:15）

用户给出新一轮独立发布 Chrome 时间窗口后，主 Agent 在启动前复核发现：0.2.40 允许空固定作者名凭据绑定，但通用 DOM 名称匹配与固定作者名校验是并列条件；若普通页面元素含 GEO 账号标签而固定作者名后来出现不同值，原逻辑仍可能通过。**因此没有启动 0.2.40 今日头条 dry-run，也没有打开平台编辑器或提交。0.2.40 不再用于真实联调。**

修复提交 `aa1f98c` 在通用匹配前强制拒绝今日头条固定作者名 `different`／`ambiguous`，覆盖“初始为空，之后出现冲突”和普通元素含目标标签两种情况。定向测试 15 项、Agent 全量 223 通过／16 跳过，Ruff 通过；随后已完成 0.2.41 打包和安装，详见上节。下一次真实 dry-run 必须使用 0.2.41 或更高版本，并重新确认独立 Chrome 时间窗口。

## 0.2.40 macOS 验收包（09:10）

基于干净提交 `c72363b23a1c928ea3585f12606ad4dcb14a96ea` 构建了只填表、禁用正式发布队列的 macOS arm64 验收包，包含知乎首航固定类别诊断与今日头条空作者名的双 Cookie 精确绑定修复。完整预打包门禁 5/5、sidecar／内置 Chrome 自检、DMG `hdiutil verify`、应用 `codesign --verify --deep --strict` 均通过。验收 DMG SHA-256 为 `225eb5efb9b300cf07bc8fa004e0a0e81204c6be615e8c2bdad3294b6a758d1d`；包及来源清单归档于 `/Users/mac/.codex/artifacts/geo-desktop-archive/0.2.40-20261030/`。0.2.40 已安装至 `/Applications/媒体矩阵-模拟任务.app`，安装后版本和深度签名核验通过；旧 0.2.39 保存在 `/Applications/媒体矩阵-模拟任务.app.backup-0.2.39-20261030`。新客户端启动后用户处理设备密钥授权；本机设备会话已恢复到租户 3 账号列表，账号 300「草莓南下」显示有效，正式发布队列仍关闭。**0.2.40 尚未做新一轮真实 dry-run**。下一步重新取得独立发布 Chrome 的短时窗口进行一次限定复测；不自动重试，不点击最终发布。

## 0.2.39 今日头条限定 dry-run（09:05）

用户允许独立发布 Chrome 的一次只填表联调后，对租户 3、今日头条账号 300「草莓南下」、文章 5707 启动 dry-run `5fa427e2-d359-4df5-9976-8a9b674ab4fd`。09:05:20 在 6% 账号身份校验停止：`desktop_account_validation_failed`，固定脱敏证据为 `target=1,fixed_selector=1,snapshot_uid=1,current_uid=1,uid_match=1,snapshot_auth=1,auth_match=1,fixed_author_state=empty`。服务端记录 `failed`、`opened_editor=0`、`checkpoint_requested=0`；同目标没有正式发布记录。没有填表或最终提交，本轮不重试。

隔离源码将固定作者元素存在但文本为空时的校验限定为：目标账号凭据快照中的 `uid_tt` 与独立认证 Cookie 均和当前浏览器会话精确匹配。缺少或变化的任一 Cookie 仍拒绝。今日头条定向测试 13 项通过，sidecar Agent 全量 221 通过／16 跳过，Ruff 通过。这一版未做真实复测；随后发现固定作者名冲突可被通用 DOM 名称匹配绕过，见上节 0.2.41 修复，不能把本次失败改记为通过。公开提交前仍需完成图片与内容核查。

## 0.2.39 恢复登录与知乎限定 dry-run（09:01）

用户完成 macOS 设备密钥授权后，0.2.39“媒体矩阵-模拟任务”已进入租户 3 的账号列表；验收包仍关闭正式发布队列。线上只读确认知乎账号 357「大模型测评官」为 `healthy`、文章 3295 为 `approved`，同目标正式记录和活动租约均为 0。经用户给独立发布 Chrome 的限定窗口，只运行一次目标文章 dry-run `dfc8ca1a-76ea-4426-bc6a-70d302125b72`；08:58:21 在固定编辑器首次导航后以 `desktop_baseline_not_ready` 停止，`opened_editor=0`、`checkpoint_requested=0`，没有正式记录或最终点击。本轮不立即重试知乎。

早停错误原先只显示“未进入固定发布编辑器”，无法区分登录跳转、路径或域名。主集成提交 `e2839c4` 在该分支补充仅固定类别的知乎首航诊断，同时使 `www.zhihu.com` 凭据范围下的合法固定 `zhuanlan.zhihu.com/write` 诊断与实际门禁一致；不扩大允许站点、不输出原始 URL、查询参数或令牌。定向 6 项、桌面 Agent 回归 219 通过／16 跳过，Ruff 通过。此源码尚未构建新验收包，0.2.39 仍会显示旧的泛化错误。下一步先按用户优先级对今日头条 300／5707 做一次独立只填表验证；知乎待新包和明确诊断后再决定是否复测。

## 搜狐首篇 24 小时观察复核（18:43）

记录 5963 于 10 月 28 日 11:23:21 对账为 `success`，截至本次核对已超过 24 小时；平台文章 ID 与公开链接仍匹配，目标账号 286／文章 3054 的桌面正式记录只有这一条。观察期间没有新增搜狐桌面正式记录或 `failed`／`unknown` 最终结果，但有一次 0.2.27 对账号 286／文章 5567 的编辑器 dry-run 失败（11:20:59 创建，`opened_editor=0`、`checkpoint_requested=0`），不能把正式提交的 0/0 样本视作已验证的低失败率。线上 `desktop_rollout_gate_config` 和状态目前仅含东方财富 6111，搜狐尚无单记录灰度和自动批准事件；不配置自动放行。下一步在 0.2.39 客户端钥匙串授权完成后，先做搜狐编辑器只填表回归，再结合真实失败率、去重与审计证据决定是否请求管理员批准。

## 0.2.39 真数据库状态机回归（18:40）

在独立 MySQL 8.4 容器 `geo-idless-mysql-20261029-1040`、独立数据库 `geo_test` 中运行 `TestDesktopPublishStateMachineMySQL` 与 `TestDesktopAutoApprovalMySQL`，两项均通过（`go test ./internal/domain/selfmedia -run "^TestDesktop(PublishStateMachine|AutoApproval)MySQL$" -count=1 -timeout 240s`）。测试实例只绑定本机 127.0.0.1:33089，未连接线上或其他项目数据库；测试容器已正常停止并移除，命名数据卷 `geo-idless-mysql-data-20261029` 保留，`scripts/dev-runtime.sh status` 为 idle。0.2.39 验收客户端 PID 19703 仍在等待 macOS 钥匙串授权，尚不能启动新的真实后台 dry-run。

## 0.2.39 线上服务端与双包启动验证（18:38）

线上先核对旧版提交 `633d8e2a`、旧二进制 SHA-256 `858efb8faa6402ce1d53c938d87eac77b106b7f644b93e6a0dceaf3f9c203c6b`、宝塔管理单进程 PID 889567、活动桌面租约 0、运行中发布记录 0；本次源码相对旧版无迁移、`contracts/` 或部署定义改动。由干净提交 `5615eb54866e4d7a26db31138b8cab3202ec8c0b` 构建 Linux amd64 静态二进制，SHA-256 `c2166adb5d46ee0b504e481ba262adf436ddabd0eaa4fa70562a8eacaf7cf568`，候选与旧版备份位于 `/beifen/geo/.rollouts/desktop-idless-5615eb5-20261029/`。通过现有 `bt-projectctl.py` 先停服再安装并启动，脚本带哈希前置校验与失败回滚；执行返回 `ROLLOUT_APPLIED`。公网 `/api/v1/version` 返回提交 5615eb54、健康 `ok`，远端二进制哈希一致、宝塔单进程 PID 1132186；记录 6111 保持 `success`、租约仍为 0。部署没有创建任务或触发平台提交。

0.2.39 验收包与正常包已分别安装到 `/Applications/媒体矩阵-模拟任务.app` 和 `/Applications/媒体矩阵-内部测试.app`，两者安装后 `codesign --verify --deep --strict` 通过。旧验收 0.2.38 和旧正常 0.2.35 分别保留在同名 `.backup-0.2.38-20261029`、`.backup-0.2.35-20261029` 目录。实测新验收 PID 19703 与新正常 PID 19827 同时出现，证明独立单实例 ID 生效；随后正常包已退出，仅验收包留在等待设备密钥授权的登录页。未运行新的真实 dry-run。用户需自行处理 macOS SecurityAgent 弹窗并恢复租户 3 会话，随后推进知乎 357／3295 的一次只填表验证。

## 0.2.39 四平台明确收稿证据集成（18:32）

主 Agent 按服务端 `ee1c0d89` → sidecar `346f9b98` → 桌面端 `d7aaa523` 顺序集成，版本提交 `7fa25973ba33883e68ed9f569f9597638817b3f1`。仅四组冻结的平台／receipt 在本次持久最终检查点、最终动作派发、无错误及租约／事件门禁满足时，可用空平台 ID 和公开 URL 确认收稿；知乎仍需本次稳定文章导航，其他弱凭证继续 `unknown`。验收构建的单实例 ID 与正常包分离，避免两个应用互相阻断。线上服务端尚未部署此修复。

集成后服务端 `go test ./... -count=1 -timeout 600s` 全通过（搜狐浏览器包约 53 秒、今日头条约 157 秒）；桌面普通与 `desktopacceptance` Go 全量测试通过，前端 16/16 测试和构建通过，sidecar `tests/test_desktop_agents.py` 232 通过、1 跳过。正常包预打包门禁 5/5，sidecar／内置 Chrome 自检通过。0.2.39 macOS arm64 正常内部包和只填表验收包由同一提交构建，SHA-256／来源清单匹配且两份 DMG `hdiutil verify` 通过。归档 `/Users/mac/.codex/artifacts/geo-desktop-archive/0.2.39-20261029/`；正常包 SHA-256 `b5c55c861ed1269682a4a624aab0c57173f9db10dd3dd88e28bdde4f8962070e`，验收包 `ebdcbef5c8340721af64fa4ec0ee74548f6007ef881f51460c394d9a126db1fc`。

0.2.39 两包尚未安装；0.2.38 验收客户端仍在等待 macOS 钥匙串授权，登录与恢复禁用，未启动真实 dry-run。下一步先处理系统弹窗并恢复租户 3 会话，再升级验收包验证正常／验收双进程可同时启动，运行知乎 357／3295 的一次有界只填表 dry-run；平台首篇最终提交仍按确切记录单次授权。无新正式发布记录或平台最终点击。

## 无公开 ID/链接的明确收稿凭证契约（18:15 冻结）

仅当本次最终提交检查点已持久化、单次最终动作已派发且 sidecar 验证的是该次动作的强凭证时，允许 `platform_post_id` 与 `published_url` 同时为空而完成 `success`：`csdn/publish_api_accepted`（本次 saveArticle 业务成功）、`baijiahao/scoped_success_ui`（本次新出现且唯一的成功或审核中弹窗）、`toutiao/publish_api_accepted`（本次签名发布 API 业务成功）、`eastmoney/publish_api_accepted`（本次最终 API 业务收稿）。三层共用这个平台/receipt 白名单，不推断平台审核结果，不伪造链接；有 ID、无 URL 时仍按现有规范化证据规则处理。知乎仍要求本次导航至稳定的 `/p/<id>`，泛化成功提示不足以完成。缺检查点、未派发、错平台 receipt、旧弹窗、仅列表跳转、恢复时证据不全或结果不确定，一律 `unknown` 且不自动重试。

主 Agent 将按服务端 → sidecar → 桌面端顺序集成三个独立 worktree 的修复；各子任务只编辑自身模块与定向测试，不编辑 `contracts/`、迁移或状态卡。集成后运行跨层门禁与 0.2.38 包的安全回归，不因修复而重新提交记录 6111。

## 0.2.38 钥匙串启动修复与成功口径复核（18:11）

记录 6111（租户 3／东方财富账号 298／文章 3931）线上只读复核为 `success`，最终提交检查点时间 16:59:44.814 未变，平台文章 ID、公开 URL 与 `published_at` 为空；17:23:33 的人工验收事件以同账号、同文章的“审核中”收稿观察作凭证。用户再次明确：平台正常收稿即发文成功，平台后续审核结果另记，不要求公开链接；不重复点击或重发 6111。服务端现有桌面跨平台人工收稿对账与测试符合此口径，无法验证本次收稿时仍保持 `unknown`。

0.2.37 验收客户端的同步钥匙串读取会阻塞窗口；0.2.38 将设备密钥读取移到 Wails 窗口就绪后，登录、恢复及令牌刷新在密钥未就绪时拒绝继续，界面显示等待或不可用状态。修复提交 `1a11ffc6`、`9af7f408`，版本提交 `d0f18e89bc1ad07f3eb47a1ffe7e3399ec7a9627`。桌面普通及 `desktopacceptance` 全量 Go 测试、前端 16/16 测试及构建通过；正常包预打包门禁 5/5，sidecar 与内置 Chrome 自检通过。

0.2.38 macOS arm64 正常内部包与只填表验收包由同一干净提交构建，来源清单 SHA-256 匹配且两份 DMG 的 `hdiutil verify` 均通过。归档：`/Users/mac/.codex/artifacts/geo-desktop-archive/0.2.38-20261029/`；正常包 `4514b0f85d71eb820a2e6d8c307fb039d642f760ecae757b90b7a81df0be24ea`，验收包 `93fbde49ae5a4192e45ad2b6f3e56a7b9a9a887160fc51866fd3f6e713834d0c`。验收应用已安装，旧 0.2.37 应用保留在 `/Applications/媒体矩阵-模拟任务.app.backup-0.2.37-20261029`，新应用签名验证通过。真实 UI 已显示“正在等待设备密钥授权”，登录和恢复按钮禁用，证明窗口不再卡死；验收进程 PID 8594 运行。旧正常 0.2.35 客户端因单实例锁已退出，租户 3 当前无活动桌面租约，共享 runtime 空闲。

下一步：用户处理 macOS 钥匙串授权并恢复租户 3 到账号列表；随后仅运行知乎 357／文章 3295 一次有界填表 dry-run，失败则记录固定诊断，不点击最终发布。百家号 287／5567 和今日头条 300／5707 仍需按前述身份、首次导航及内容门禁逐项推进；三平台均无正式发布记录。

## 0.2.37 三平台诊断集成与双包（17:54）

主集成提交 `c920751452369075ec3021eb592d720d9d6859b5` 依次包含服务端跨平台“审核中=已收稿”回归测试、百家号首次导航拒绝脱敏采证、知乎固定编辑器域名限定修复、今日头条固定作者名类别诊断、桌面安全解析展示以及版本 0.2.37。服务端 `go test ./...`、sidecar 聚焦 `269 passed, 1 skipped` 与 Ruff、桌面 `go test -tags desktopacceptance ./... -count=1`、前端 14/14 测试及构建均通过。预打包门禁 5/5，sidecar 和内置 Chrome 自检通过。

macOS arm64 正常内部包与只填表验收包均已由上述干净提交构建，`hdiutil verify` 和 ad-hoc 应用签名验证通过，归档于 `/Users/mac/.codex/artifacts/geo-desktop-archive/0.2.37-20261029/`。正常包 SHA-256 `33b03e50d2f5adecc293874e1496490fcab68997bd3e37ce398fd3fc148ff7e3`；验收包 SHA-256 `ae1dd58c37553bb29c2d15fb11e7a25b56d4de834905644a7be6e8789256f832`。验收包已安装到 `/Applications/媒体矩阵-模拟任务.app`，旧 0.2.36 包保留于 `/Applications/媒体矩阵-模拟任务.app.backup-0.2.36-20261029`；正常 0.2.35 客户端仍在运行，0.2.37 正常包尚未安装。共享运行环境锁空闲。

平台下一步：知乎仅在凭据范围为 `www.zhihu.com` 时容许固定 HTTPS `zhuanlan.zhihu.com/write` 编辑器，作者身份等门禁保留；下一次 dry-run 需读取固定 `zhihuOrigin` 类别确认真实跳转。百家号未放宽刷新门禁，新版会显示首次拒绝的导航序位、Agent 导航结果、渲染请求门禁与三项未绑定 CDP 事件布尔，以一次限定 dry-run 定位来源。今日头条账号 289/300 的平台主体哈希均为空，固定作者名与 GEO 名称冲突；新版仅显示固定类别，需核实并绑定真实作者昵称。**三平台均未创建新正式记录、未最终提交。** 17:56 线上只读再核对：知乎 357/3295、百家 287/5567、头条 300/5707 的账号均标 healthy、文章均 approved，同租户正式记录和验收尝试均为 0、当前无活跃平台熔断；健康标记的最近检查在凌晨，不能替代当前登录态。知乎 3295 无正文图片、内容风险最低，优先作为新版单次限定 dry-run；百家和头条正文各三处引用同一图片，公开提交前须核对授权、图文对应与企业数据。0.2.37 验收客户端启动后系统日志停在钥匙串读取，电脑操作接口超时；已请用户处理弹窗并进入租户 3 账号列表。CSDN 5913 的内容表述选择仍待回复，不据此创建正式记录。



## 0.2.36 macOS 双包与下一条 CSDN 目标（17:33）

集成源码 `762f4fa28e885ee771fe000e2c869271e2044da4` 增加东方财富单次收稿回执处理并将桌面版本升为 0.2.36。正常内部包和只填表验收包均已在同一干净源码提交上构建，编译企业地址 `https://geo.shanxiqilaike.com`，均为 macOS arm64 ad-hoc 签名。预打包门禁 5/5、sidecar 自检、内置 Chrome 自检、两个 DMG 的 `hdiutil verify` 均通过；桌面 Go 全量测试、前端 14 项测试和构建通过。包及 provenance 已归档于 `/Users/mac/.codex/artifacts/geo-desktop-archive/0.2.36-20261029/`：正常包 SHA-256 `bc397b2cf12165dd0a5ff1db63fdeddf5668bb55c6415dba547f5bd0b542e55b`；验收包 SHA-256 `8bb43cb3f77dfb2a437d5d743af2c30dabaf2e3cf866ab985eb08ec398e3701a`。验收包已安装为“媒体矩阵-模拟任务”；旧包备份于 `/Applications/媒体矩阵-模拟任务.app.backup-0.2.35-20261029`。正常 0.2.35 应用仍在运行，正常 0.2.36 包尚未安装；运行时独占锁已释放。

线上只读核对下一目标：租户 3 / CSDN 账号 291“孟津葵Gilda” / 已审核文章 5913。0.2.28 的目标 dry-run 在 13:35:20 通过，12 小时服务端证据至 10 月 30 日 01:35:20 有效；技术验收事件 4 已接受，最低版本 0.2.28。该账号健康、文章自 dry-run 后未改、同目标无正式记录或验收尝试、无当前熔断；CSDN 仍未配置单记录灰度，也未批准自动提交。下一步先确认新验收包登录，再做一次 0.2.36 的真实后台只填表回归；文章 5913 正文含三处同一图片引用，且将 T/CAPT 026—2026 团体标准称为“国家标准”；部分统计和效果数据缺少可核实来源。已向用户提出修正或沿用原审核稿的选择，答复前不创建正式发布记录。百家号 6% 刷新、今日头条作者身份、知乎域名基线仍是各自阻断点。**没有创建 CSDN 正式记录，没有平台最终点击。**



## 东方财富 6111 已按平台收稿对账成功（17:25）

用户确认东方财富账号 298「科技指南」的文章 3931 在内容管理显示“审核中”，并明确所有平台正常收稿即算发文成功，平台审核是否通过另记。服务端修复 `633d8e2a` 增加带账号、文章、审核中状态及观察时间的企业管理员人工核对凭证；没有平台文章 ID/公开 URL 时保持空值，不伪造链接。修复后的线上服务端版本接口为 `633d8e2a731ebd306b55aa40e17a6f522e85b840`，健康正常，BT 单进程 PID `889567`，二进制 SHA-256 `858efb8faa6402ce1d53c938d87eac77b106b7f644b93e6a0dceaf3f9c203c6b`，旧版备份于 `/beifen/geo/.rollouts/desktop-pending-review-633d8e2-20261029/geo-server.previous`。企业工作台已加载新版内嵌资源。

17:23:33 CST 经已登录的租户 3 企业工作台，仅将原记录 `6111` 人工对账为 `success`；追加式审计事件 ID `76` 记录操作人 ID `4`、目标账号 `298`、文章 `3931`、`platform_review_status=pending_review` 与观察时间。只读数据库复核 `final_submit_started_at=16:59:44.814` 未变、平台 ID/URL 与 `published_at` 均为空、文章 3931 为 `published`。页面显示“成功 · 平台审核中”。桌面单记录灰度状态转为 `observing`，观察起点 `17:23:33`；**没有自动最终提交批准、没有放量，也没有第二次平台点击**。此前 `unknown` 是对账前状态，已被上述审计确认取代。

同一修复允许未来东方财富单次最终 API 明确返回业务收稿成功时，即使尚无公开 ID/URL 也完成服务端 `success`；仅内容列表跳转仍不足以自动确认。后续 sidecar 修复 `0d919444` 将与本次最终点击绑定的延迟页面跳转留在提交后观察窗口，独立人工操作仍暂停；集成后的百家号/东方财富聚焦测试 `357 passed, 19 skipped`。Go 全量测试、工作台单测与构建、主 checkout 边界审计通过。该 sidecar 提交已推送，尚未重打桌面包或运行新的真实平台提交；当前 0.2.35 客户端不会自动获得此修复。

## 东方财富单记录灰度与待对账结果（17:12 历史状态，见上方已解决记录）

线上企业工作台以租户 3、文章 3931《2026年10月西安 GEO 优化是什么意思》、东方财富账号 298「科技指南」提交一次桌面发布任务，生成唯一记录 `6111`，创建于 2026-10-29 16:50:49 CST；`execution_channel=desktop`、`declare_ai_generated=1`，同租户文章 3931 无其他正式发布记录。超管系统设置已将桌面专用 `desktop_rollout_gate_config` 保存为 `{"eastmoney":{"phase":"canary","canary_account_id":298,"canary_record_id":6111}}`，再次读库匹配；原线上灰度配置未改。

正常 0.2.35 客户端恢复租户 3 会话后，手动开始唯一待领任务，记录 6111 于 16:58:52 到达 `manual_final_waiting`、88%，账号和文章与目标匹配；未由 Agent 自动提交。用户在独立东方财富 Chrome 单击最终发布，事件 20 `manual_submit_requested` 记录 `pointerdown` 且目标绑定，事件 21 于 16:59:44 写入持久化检查点，`submitInitiator=human`。之后出现页面导航与人工活动，恢复校验被阻断；17:00:33 客户端本轮结束为“待核验 1”，数据库记录 `unknown`、`submit_result_unknown`，平台文章 ID/链接为空。用户在内容管理列表看到文章“审核中”，并明确平台收稿即算成功、窗口已关闭且无需继续核对。当时服务端因缺少 ID/链接仍保持 `unknown`，灰度状态为 `failed/unknown`；17:23 已按上节完成审计对账。**禁止再次点击或重试**。

代码复核发现桌面人工成功核对错误地使用仅五平台自动批准名单，导致东方财富凭证即使有效也会被拒绝。提交 `736b1bbaa3a1507ee5ce5f5423ec8e6b538c5f7e` 已改为桌面发布支持名单，并为东方财富、知乎加有效凭证测试；聚焦测试和 `go test ./...` 通过。Linux 二进制 SHA-256 `3f512ff991a6bfd81732e5790449b017b1849b0c4b3484756b4187f616d36178` 已上线，`/api/v1/version` 返回该提交、健康接口正常、BT 单进程 PID `841619`；原二进制备份于 `/beifen/geo/.rollouts/desktop-manual-review-736b1bb-20261029/geo-server.previous`。首次切换时运行中二进制路径变为 `(deleted)`，BT 管理器拒绝重启；随后核对原 PID/命令行/旧版哈希后对该 PID 温和终止，安装新版并由 BT 管理器正常启动，最终没有双进程。自动最终提交批准范围未改。用户明确：平台正常收稿后即算发文成功，平台审核中也算成功；公开展示是否审核通过是独立状态。服务端仍须以本次提交的可验证凭证确认收稿，未知结果不自动重试。

## 当前联调范围与集成状态（16:50）

用户将有限联调优先级改为今日头条、知乎、百家号、东方财富；“头条”暂按今日头条理解。简书新增账号会话已取消，原账号 302 未覆盖，简书暂缓。搜狐记录 5963 已真实成功发布，不重发；CSDN 已有验收事件但本轮暂不创建正式任务。所有新平台自动最终提交仍未批准；东方财富当前新记录与门禁见上节。

只读筛选租户 3 的新文章：知乎 3295《2026年9月西安生成式引擎优化是什么？企业落地要点解析》；东方财富当前目标 3931《2026年10月西安 GEO 优化是什么意思》已通过 dry-run。原候选 3298 在百家号账号 221 有 `unknown` 最终提交记录 3732，被租户「全部去重」正确拦截；5760 因正文图片无法逐张核验而停止。今日头条继续用 5707，百家号继续用 5567。所有候选都只用于填表；真实公开提交前仍须核查原文与确切记录并另行获得单次授权。

主集成 worktree /Users/mac/work/.geo_system-worktrees/task-882639c1，分支 codex/task-882639c1，服务端 → sidecar → 桌面端依次集成。关键改动：桌面专用灰度配置与线上配置隔离；百家号首次导航关联并锁定首个拒绝证据；知乎、东方财富固定作者身份、编辑器内容回读与本次提交收稿凭证校验。东方财富内文图片任务在编辑器写入前停止；不以 UI 文案、历史列表或预览链接作为成功。集成修正提交 cf73ea0，东方财富提示修复 2d125e54，知乎脱敏域名诊断 a184c5d6。执行器合并后专项测试 268 通过、1 跳过；服务端 go test ./...、桌面端 go test ./... -count=1 通过；服务端两个 MySQL 状态机集成测试在独立 MySQL 8.4 容器真实通过，容器已停止、数据保留。两个 sidecar 修复在子工作树分别通过 284 项和 202 项聚焦测试；主集成打包门禁再次 5/5 通过。

0.2.34 macOS 正常内部包及验收包均由提交 `9d4db939` 构建；预打包门禁 5/5、sidecar/Chrome 自检、DMG 映像校验及 ad-hoc 应用签名验证通过。正常包 SHA-256 `42dc926d9e7e758e527646ecf1096107fc6e0ed7be0fb8191dd888fe3d7429f7`；验收包 SHA-256 `4d62bd43bd116ae4487e1fa24460fdc7ee699bb4975575bf55d0f8e79acacbb1`。两包及来源清单归档于 `/Users/mac/.codex/artifacts/geo-desktop-archive/0.2.34-20261029/`。验收包已安装于 `/Applications/媒体矩阵-模拟任务.app`，旧 0.2.33 应用备份，租户 3 设备会话恢复成功。

0.2.35 macOS 正常内部包与仅 dry-run 验收包均由提交 `be94aee9cc3ad7e9783e720f44993a4f4d7fe56a` 构建；打包门禁 5/5、sidecar/Chrome 自检、DMG 校验与 ad-hoc 应用签名验证通过。正常包 SHA-256 `6f7773a851bcf7958822c54690c9bd67d22645f61401d8050b6aed335fdf3fae`；验收包 SHA-256 `0a443deb45cff5232b3038033a970a16b75df26a549a91b6f02c5d30384a7d3f`。两包及来源清单保存在 `/Users/mac/.codex/artifacts/geo-desktop-archive/0.2.35-20261029/`。0.2.35 验收包已安装于 `/Applications/媒体矩阵-模拟任务.app`，0.2.34 应用备份为 `/Applications/媒体矩阵-模拟任务.0.2.34-pre-0.2.35.app`；安装后版本与深度签名核验通过。客户端已通过本机设备会话恢复租户 3 登录。0.2.35 正常内部包也已安装于 `/Applications/媒体矩阵-内部测试.app`，原 0.2.26 应用备份为 `/Applications/媒体矩阵-内部测试.0.2.26-pre-0.2.35.app`，安装后的版本和深度签名核验通过；正常客户端尚未启动。打包生成的受跟踪 `frontend/dist/index.html` 已恢复，源树未留下构建差异。

用户提供独立 Chrome 时间后，仅对知乎账号 357「大模型测评官」、文章 3295 启动一次 0.2.34 目标文章 dry-run。任务在打开编辑器的 6% 由 `desktop_baseline_not_ready` 停止，客户端显示“发布页域名不符合安全基线”；未进入编辑器，也未请求最终提交检查点。本轮不连续重试；下一步只读核对跳转主机、登录态和允许域名，再决定是否修复。今日头条账号 289/300 的固定作者名校验仍不通过，不能以空昵称或 Cookie 绕过。百家号 0.2.34 的限定复测仍在 6% 暂停，已按约定停止，不再重复运行。东方财富账号 298 的健康标记仍需真实后台验证。所有 dry-run 只填表并在最终提交前停止，结果未知不自动重试。

百家号账号 287、文章 5567 的 0.2.34 限定 dry-run `556a7afe-d772-4278-95fc-6aaeff12d597` 再次在 6% 暂停，首拒门禁为 `requestPresent`、首人工活动为 `navigation`，后续脚本 reload 证据不能追认首次缺失请求。主 Agent 按约定立即停止，客户端确认“模拟已取消，未进入最终提交”；本轮不再重试百家号，转向东方财富。知乎 6% 域名基线问题的静态候选原因是账号凭据包域名范围与固定 `zhuanlan.zhihu.com/write` 不一致，或导航至登录页；尚未拿到脱敏域名类别证据，不能据此扩大允许域名。

东方财富账号 298 对文章 3298 的首次 0.2.34 dry-run 在服务端准备阶段被 409 阻断，未产生 run 或打开编辑器。线上只读核对确认百家号跨平台 `unknown` 记录 3732 与租户 `selfmedia_dedup_mode=all`，去重拦截正确。用户随后同意用文章 5760 仅做填表；服务端创建 run `6e317c44-9356-490d-97b6-d42ba0ea8d1c`，sidecar 在 `publishStart` 的预检发现正文图片无法逐张核验，返回固定 `invalid_params`，服务端 run 状态 `failed`、`opened_editor=0`、`checkpoint_requested=0`，浏览器没有启动。客户端把这一内容门禁显示成泛化参数错误；独立 sidecar 修复 `365b43c` 已提交，待主集成并在下一包验证，不移除图片门禁。

用户再确认文章 3931《2026年10月西安 GEO 优化是什么意思》仅用于填表后，东方财富账号 298 的 0.2.34 目标文章 dry-run `3d43e9fd-96c2-4203-9a0b-b9f7e593b66d` 通过。线上数据库只读核对：`tenant=3`、`account=298`、`article=3931`、`platform=eastmoney`、`client=0.2.34`、`declare_ai_generated=1`、`status=passed`、`opened_editor=1`、`checkpoint_requested=0`、`platform_post_id=dry-run`，完成时间 2026-10-29 16:23:53 CST；同目标正式记录与验收尝试均为 0。文章正文含待核实的行业表述，用户已核对并允许按当前内容原样公开发布；此结果只证明填表安全停止，不等于平台收稿或自动放量。下一步登记脱敏验收证据、核对文章原文与真实账号后再考虑单记录灰度；首次最终提交仍须针对确切记录单独授权。

旧本地服务端完整包 `geo_system/server/release/geo-system-release-20261029.tar.gz` 的 SHA-256 为 `3a5bffb7485dd2509b9c27a38f1b47d24452ef4d1f4ca1fc1ca54ff896eef917`，来源 `46f31e5f2ef8cb4d9aabfdb31ac6ebdd65299f99`，未上线。最新完整包 `geo_system/server/release/geo-system-release-20261029-2.tar.gz` 的 SHA-256 为 `503cc3b6e4c0d8efad767228e64c4b2cae770204c1ce6a1b96c5ac2fec9c1850`，manifest 来源 `709dcc1ab09f5cd188a6e5bdbfe9a331cf336aa2`；服务端二进制 SHA-256 `9556e89d21a74c49f93ff66313f5b51506fd13070052f5663816009768961239`，sidecar 归档 SHA-256 `263c6b63d578f7838cf229eb82a98385177a8fb8ef8ee61d7dbaca235cfdd135`。线上已从 `aafe4512` 受控切换到 `709dcc1`，公网版本接口一致，BT 单进程 PID `749586`，旧二进制与 sidecar 备份在 `/beifen/geo/.rollouts/desktop-five-platform-709dcc1-ddJskVsj/backup`。桌面专用灰度配置当前为空，东方财富自动最终提交未批准。

东方财富 0.2.34 脱敏验收报告已在固定提交 `709dcc1`：`docs/acceptance/eastmoney-desktop-dry-run-0.2.34-20261029.md`，文件 SHA-256 `683387390fe13c015f607719445d66f90aed2e2b1a29b4b041d11ef95222957d`。线上超管验收事件 ID 5 于 16:46:54 CST 登记为 `accepted`，最低客户端版本 `0.2.34`，报告 URL 与 SHA-256 匹配，认证操作人 ID 1；页面仍显示自动最终提交不适用。该登记只记录技术验收，没有创建正式任务或开放单记录灰度。

## CSDN 平台验收已登记（15:17）

线上超管“桌面平台验收”现显示 CSDN `已验收`、最低客户端版本 `0.2.28`、报告 SHA-256 `fc72337a921b3bb349a87c3c5560848e7232e761177aa5ba0de1a659d036e6d1`、自动最终提交 `未批准`。数据库只读复核事件 ID 4：`accepted`、操作者 ID 1、2026-10-29 15:17:31 CST；同目标正式记录仍为 0。目标 dry-run `cf9fe468-5df7-49b7-93da-dccd8c6088f0` 为 `passed`、`opened_editor=1`、`checkpoint_requested=0`，至 10 月 30 日 01:35:20 CST 有效。代码与契约允许 0.2.33 使用 0.2.28 的通过证据，仍要求同账号、文章、内容配置摘要。当前 `rollout_gate_config.csdn` 是线上 `manual_open`，线上原键保持 `manual_open`；桌面新键与线上键已在集成源码中隔离，但尚未部署。桌面专用灰度键隔离已在集成分支通过聚焦测试，但尚未部署；主 Agent 暂不改灰度配置、不新建正式记录，待部署后再推进。下方历史记载的“新客户端须同版本重跑”已失效，不作为操作依据。

简书按用户更新暂缓，原账号 302 未改。百家号首拒的 `requestPresent=false` 只说明缺 renderer 导航请求，`firstHumanEventType=navigation` 是守卫拒绝后自标记，不能证明用户刷新；若继续修复，需以 Agent 导航返回的 loader ID 关联同主框架、固定 URL 的文档请求，不能凭时间或路径放行。

## 简书 0.2.33 dry-run（15:10）

用户允许独立 Chrome 两分钟后，仅对租户 3、账号 302「S1234」、文章 5760 执行一次目标文章 dry-run，run `f9f81259-f68e-4b02-a5dd-8e62d9d0e743`。简书创作中心跳至登录页，客户端以 `login_required` 停止；主 Agent 关闭客户端。服务端只读核对：`failed`、`opened_editor=0`、`checkpoint_requested=0`，同目标正式发布记录 0，联调进程退出。下一步需账号持有人在独立发布 Chrome 中重新登录简书并核对固定账号身份；当前健康标记不能替代真实创作页登录态。未进行填表或最终提交。

## 今日头条备选账号 0.2.33 dry-run（15:08）

按平台受阻后推进下一平台的约定，用户允许独立 Chrome 两分钟。租户 3、健康账号 300「草莓南下」、文章 5707 的 run `d97fd484-d92c-4c68-8484-8522ad83dc64` 在账号身份校验失败，客户端显示 `desktop_account_validation_failed`。固定脱敏证据 `target=1,fixed_selector=1,snapshot_uid=1,current_uid=1,uid_match=1,snapshot_auth=1,auth_match=1`：授权快照与当前 UID/会话匹配，但页面存在固定作者名且未与企业账号标签匹配；当前安全策略不以 Cookie 覆盖固定作者名。主 Agent 关闭客户端；服务端只读证实 `failed`、`opened_editor=0`、`checkpoint_requested=0`，同目标正式记录 0。账号 289 曾有同类身份不匹配，今日头条本轮不清空姓名或放宽身份门禁，转向简书。后续需平台页面固定作者名与目标账号的明确映射证据。

## 百家号 0.2.33 限定复测与阶段结论（15:06）

用户明确允许独立 Chrome 最后一次限定 dry-run。租户 3、账号 287、文章 5567 的 run `c2d8d795-ecab-430b-b43d-8660115bf911` 在 6% 因 `human_active navigation` 暂停；首个被拒 gate 固定为 `requestPresent`，首个活动类型 `navigation`，后续脚本 reload 的 CDP 文档证据虽匹配，仍不得清除早期人工标记。主 Agent 立即停止并关闭客户端；服务端只读证实 `cancelled`、`opened_editor=0`、`checkpoint_requested=0`，同目标正式发布记录 0，联调进程已退出。该证据说明最早导航没有 renderer request，现有安全门禁不可放行。百家号本阶段标记为受阻，不再连续重跑；按计划转向今日头条及简书。账号 289 今日头条历史身份不匹配，读库另有同租户健康账号 300「草莓南下」；文章 5707 当前无正式发布记录，可在下一次独立窗口做只填表 dry-run。

## 百家号 0.2.33 首次导航修复（待打包与真实验证）

sidecar `f81b03e` 与桌面端 `7187235c` 已按顺序集成。首次百家号 bootstrap 导航允许最多 0.5 秒等待同主框架、精确 URL、loader、renderer request/start/Document 三证据；等待期间填表写入被阻塞。重叠导航、真实 DOM 人工事件、浏览器侧刷新、缺证超时仍暂停；首个拒绝门禁及首个人工事件以固定脱敏值锁定，后续刷新不能覆盖。子工作树 sidecar 聚焦测试 240 通过、1 跳过；桌面验收 Go 测试、前端 14 项测试及构建通过。主集成版本提交 `c834fff39f7bfa0f4a93e3fb478b66ff16c72993` 的完整预打包门禁 5/5、sidecar/Chrome 自检、DMG 校验与 ad-hoc 签名验证通过；0.2.33 验收 DMG SHA-256 `cc39bbb74c82465bb8c493851ecb41760af1344ff16d2ddc1546e0bc17be9bb7`，已归档到 `/Users/mac/.codex/artifacts/geo-desktop-archive/` 并安装，旧 0.2.32 应用已备份。待一次真实 dry-run 验证。若仍无法进入编辑器，停止百家号本轮尝试并推进下一平台。

## 百家号 0.2.32 真实复测（14:50）

用户明确授权独占独立 Chrome 两分钟后，仅对租户 3、账号 287、文章 5567 执行一次 0.2.32 dry-run，run `536bfdfd-fdf6-4f96-b270-59c433534229`。6% 仍因 `human_active navigation` 暂停；主 Agent 立即停止，客户端显示取消且未进入最终提交。新增固定诊断显示脚本 reload 的请求、主框架文档、URL 与 loader 均可匹配，但消费时 `humanClear=false`、`bootstrapGenerationMatch=false`，表示更早已登记人工活动；当前不能认定是用户实际输入，也不能据后续匹配证据放行。只读数据库核对：状态 `cancelled`、`opened_editor=0`、`checkpoint_requested=0`，同账号同文章正式发布记录 0。客户端及独立 Chrome 进程均已退出。下一步静态定位首次人工事件和事件顺序，不再反复运行真实百家号模拟；如果仍无法安全完成，则将百家号列为平台阻塞并推进下一平台。

## 百家号 0.2.32 隔离修复（待打包与真实验证）

sidecar `b3e78af7` 与桌面端 `9eb311ec` 已按顺序集成于隔离分支（当前 `1fdfd239`，随后升级版本）。sidecar 不再要求 CDP 的 requestId 等于 loaderId，也允许 Network Document 事件在 Page frameStartedNavigating 前到达；仍要求已有页面脚本导航请求、同一主 frame／精确编辑器 URL／loader、脚本发起、请求新鲜度、无人工介入和无最终提交检查点。最多 3 次／60 秒，第 4 次明确以 `bootstrap_redirect_limit` 停止；浏览器侧刷新仍暂停。桌面端只解析和显示 20 个固定布尔诊断，不显示 URL、请求 ID 或正文。sidecar 定向测试 233 通过、1 跳过；桌面 Go 测试、前端 13 项测试及构建在子工作树通过。主集成版本提交 `8d6c62c8dfd35901016de52a838872795c890240` 的打包门禁 5/5、sidecar/Chrome 自检、DMG CRC 与 ad-hoc 签名验证已通过；验收 DMG SHA-256 `1acc60cf423adaea96305c2f76f64a5627537d5b76e17a8182b59316e43de6de`，已归档至 `/Users/mac/.codex/artifacts/geo-desktop-archive/` 并安装为 `/Applications/媒体矩阵-模拟任务.app`。旧 0.2.31 应用保留。下一步只运行一次真实百家号 dry-run；若仍持续刷新或触顶，则记录平台阻塞并转向下一平台。该阶段不新建正式发布记录，不执行最终提交。

## 百家号 0.2.31 真实导航诊断（14:40）

用户明确提供两分钟独立发布 Chrome 窗口后，租户 3、账号 287、文章 5567 的 0.2.31 run `1e98add5-6533-41ca-86d3-506f9c35cfa8` 在 6% 暂停。客户端白名单诊断为 `requestReason=reload`、`navigationType=reload`、`networkInitiator=script`、`sameEditorPath=true`、`cdpAttached=true`、`allowed=false`、`redirectCount=0`、`limitHit=false`。用户仍观察到页面持续刷新；主 Agent 立即停止并关闭独立发布会话。服务端只读核对：`cancelled`、`opened_editor=0`、`checkpoint_requested=0`，同目标正式记录 0。此证据确认页面脚本刷新，且不是次数或时间上限；具体未匹配条件尚未从诊断中暴露。sidecar 子 Agent 在隔离工作树检查 CDP 事件先后与 loader/request ID 关联，只加固定布尔诊断并在证据充分时修复；不再重复真实测试直到定位。

## 百家号 0.2.31 诊断可见性修复（14:34）

桌面端诊断交付 `c2e4160a` 已集成：暂停状态消费固定枚举事件，取消时在关闭 sidecar 会话前最多再读取 1 秒，并把白名单字段保留在结果及界面；缺失、超时或非法 payload 不改变取消结果，也不显示原始数据。子工作树 `go test ./...`、`go test -tags desktopacceptance ./...`、前端 13 项测试及构建通过。`0.2.31` 验收模拟包来源主分支 `647782d8`，完整打包门禁 5/5、sidecar 与 Chrome 自检、安装签名验证通过；DMG SHA-256 `19122268a89486087b35b78c33521ad5b1dfd519c755dc36aadb7883e13e2a73`，保存在本机 `/Users/mac/.codex/artifacts/geo-desktop-archive/`。主分支已快进推送，旧 0.2.30 应用已备份；等待一次真实 dry-run 取得线上分类。

## 百家号 0.2.30 复测与诊断链缺口（14:28）

`0.2.30` 验收模拟包由主分支 `79f5640ea37b525a8826996f5dc6c264e1c6c41d` 构建，打包门禁 5/5、sidecar 与 Chrome 自检、安装签名验证通过，DMG SHA-256 `ddb718985a45e65b5af6f95637ed1738805eb4cb54cb449924fe2aef1e74c039`，保存在本机 `/Users/mac/.codex/artifacts/geo-desktop-archive/`。主分支已快进并推送该提交。旧 0.2.29 应用已备份。

用户关闭旧独立 Chrome 标签并同意独占诊断后，租户 3、账号 287、文章 5567 的 run `a6d70070-4cbe-47ba-9693-adc7f367624e` 于 14:27:28 启动，仍在 6% `human_active navigation` 暂停，14:27:43 主 Agent 停止。服务端只读核对：`cancelled`、`opened_editor=0`、`checkpoint_requested=0`，同目标正式记录 0。sidecar 的 `bootstrap_navigation_diagnostic` 尚未被桌面协调器消费，取消后无法读取具体枚举；不能据此认定线上导航是脚本刷新。桌面端子 Agent 正补安全展示与取消结果；未完成前不再运行真实百家号 dry-run。

## 百家号 0.2.29 真实复测（14:16）

0.2.29 macOS 验收模拟包来源提交 `2c468d28`，预打包门禁 5/5、sidecar/Chrome 自检和安装签名验证通过；DMG SHA-256 `6d57edcc00753440b41f8fb43f341bb59b97876e66b98b17f1bdf516f54aff3d`，保存在本机 `/Users/mac/.codex/artifacts/geo-desktop-archive/`。旧 0.2.28 应用已备份为 `/Applications/媒体矩阵-模拟任务.0.2.28-pre-0.2.29.app`。

租户 3、百家号账号 287、文章 5567 的 0.2.29 run `8c012dd4-ebd6-4d04-9d35-334c79cbf033` 于 14:15:55 开始，6% 显示最近人工事件 `navigation` 后暂停，14:16:14 主 Agent 停止。服务端只读核对为 `cancelled`、`opened_editor=0`、`checkpoint_requested=0`，同目标正式记录 0。用户看到 `/builder/rc/edit?type=news` 持续刷新。隔离 Chromium 实验表明页面脚本 `location.reload()` 的 CDP 序列与浏览器手动刷新不同；0.2.29 白名单明确排除 `reload`，因此仍会暂停。此项尚属吻合机制，待脱敏事件诊断和下一次真实 dry-run 证实；在此之前不再启动百家号模拟。

后续修复 `a1e827d8` 已集成：页面脚本刷新须同时满足同一主框架、URL、loader 的 CDP 导航请求、导航开始及 Document 网络请求，且网络 initiator 为 `script`；浏览器侧刷新或任一证据不符仍暂停。只记录固定枚举与布尔诊断。子工作树定向测试 229 通过、1 跳过；集成客户端版本升至 `0.2.30`，待主工作树门禁、打包和真实 dry-run。

## 百家号 0.2.28 复测与修复（14:08）

目标仍为租户 3、账号 287、文章 5567。两次 0.2.28 真实后台 dry-run `e8b5f166-209e-469b-be48-e950c83161f6`、`7c7eb021-a537-414c-86d1-e3a58edf1c4a` 均在 PublisherAgent 6% 触发 `human_active`，用户观察到百家号页面持续刷新。主 Agent 停止后数据库均为 `cancelled`、`opened_editor=0`、`checkpoint_requested=0`，同目标正式记录仍为 0。停止模拟后标签页关闭，无法据此判断页面自身是否持续刷新。代码显示编辑器 bootstrap 的延迟顶层导航超过 1.5 秒会被视作人工操作；子 Agent 已完成修复并由主 Agent按 sidecar→桌面端集成：sidecar `9acdd12e` 仅在 CDP 双事件证明为平台脚本/响应头发起、同一固定编辑器路由的 bootstrap 跳转时继续，最多 3 次/60 秒；CDP 证据缺失、人工输入、浏览器刷新、跨路径及基线后跳转仍暂停。边界测试 `916811a0` 补充 60 秒超时与最终 checkpoint 阻断；子工作树定向测试 225 通过、1 跳过，主集成树在补充测试前 223 通过、1 跳过。真实 Chrome 兼容性仍待新版包一次 dry-run 验证。

桌面端取消/暂停提示修复已集成为 `56ab0509`，版本提交为 `4ff5c98`：取消后显示“模拟已取消”，暂停显示脱敏事件类型，避免 `context canceled` 原样显示。真实平台问题未因该 UI 修复而判定解决。桌面包版本已改为 `0.2.29`；主集成树 `go test -tags desktopacceptance ./...`、桌面前端 11 项测试通过，待完成打包门禁后构建新的验收模拟包；0.2.28 的 CSDN 证据仍按其完成时间有效，若改用新客户端完成正式记录需同版本重跑对应 dry-run。

## 线上验收入口部署（13:51）

超管“桌面平台验收”页面已集成至主分支 `aafe4512d48122a8146177acdf58681952661ab6` 并推送。管理端 `npm ci`、`npm run build`、发布预打包门禁 5/5 通过。轻量服务端包 `geo_system/server/release/geo-system-release-20261029-2.tar.gz` 的 SHA-256 为 `60fd622f5ebf3abde7880f02094152a2c7d60049653df5dcf4e2779d1eb18c66`，manifest 来源与提交一致；仅刷新管理端嵌入资源，不含数据库迁移。线上已通过带旧版本、哈希、单进程校验及失败回滚的原子部署，从 `8f6d2a0` 更新至 `aafe4512`；`/api/v1/version` 验证通过，当前单进程 PID 200439，原二进制备份 `/beifen/geo/.rollouts/desktop-acceptance-before-aafe451-20261029/geo-server`。

页面入口 `https://geo.shanxiqilaike.com/admin/desktop-acceptance` 的浏览器 GET 返回 200 且加载新版资源。13:56 复查时 Chrome 超管页已跳至登录；数据库中 CSDN 验收事件仍为 0，租户 3/账号 291/文章 5913 的正式发布记录仍为 0。0.2.28 dry-run `cf9fe468-5df7-49b7-93da-dccd8c6088f0` 保持 `passed`、`opened_editor=1`、`checkpoint_requested=0`。尚未配置单记录灰度；已请用户恢复超管会话。登记后须只读核对追加事件、最低版本 `0.2.28` 与报告 SHA，再进入指定记录灰度；不触发自动批准或最终发布。

## 0.2.28 验收包与当前阻塞

主分支与集成分支此前快进至 `9b4da857` 并推送 Gitee。0.2.28 将修复后的源码与旧 0.2.27 客户端区分，避免服务端最低版本门禁误接受旧包。macOS **dry-run 专用包**已构建：`geo_system/desktop-login/build/macos/MediaMatrix-0.2.28-macos-arm64-acceptance-dry-run.dmg`，108684706 字节，SHA-256 `ffba760d4db9932beef4143be1e0271926fd10ad97dd01dc263596e8d6f9f100`；预打包门禁 5/5，通过 sidecar 与 Chrome 自检。用户处理 macOS 授权后，0.2.28 已安装并运行于 `/Applications/媒体矩阵-模拟任务.app`，安装后的 `Info.plist` 版本为 `0.2.28`、来源提交为 `9b4da8574e9fa9e90f2502fb3c5e3f96136e1bea`。旧包保存在 `/Applications/媒体矩阵-模拟任务.0.2.27-pre-0.2.28.app`。

**CSDN 0.2.28 真实后台 dry-run 已通过**：租户 3、账号 291、文章 5913，运行 `cf9fe468-5df7-49b7-93da-dccd8c6088f0`，13:35:20 CST 完成；服务端证据 `opened_editor=1`、`checkpoint_requested=0`、客户端 `0.2.28`、快照摘要与上次一致。同目标正式 `publish_records` 仍为 0。[新版脱敏报告](acceptance/csdn-desktop-dry-run-0.2.28-20261029.md)已推送于固定提交 `3bb2e8ae58d8cebc3f68ef705a7e3bf2549af6f6`，SHA-256 `fc72337a921b3bb349a87c3c5560848e7232e761177aa5ba0de1a659d036e6d1`；通过证据依完成时间起 12 小时有效。线上超管已重新登录，验收事件、单记录灰度及最终提交尚未配置；登录后 Chrome 正由用户操作，待可控时登记。

今日头条账号 289 的会话标识匹配，但固定作者名与企业端名称不一致。用户建议留空；保留身份门禁，不通过清空名称放行。百家号编辑器刷新问题待 0.2.28 的有限诊断复测。搜狐与简书待路由回归。各平台均未新建正式发布记录或执行最终提交，桌面自动批准仍为零。

## 本轮进展

集成分支 `codex/desktop-five-platform-rollout` 已加入账号身份、CSDN 图片映射、百家号有限重载与安全诊断、搜狐及简书路由验活修复；当前源码 `915469935008a8eda1b6b46c4652d126f3c654ba`。新 macOS 验收模拟包来源为该提交，SHA-256 `53ebfaa64ebfbc48c7ef534d8a2daef01358b63d5d18a449d410c96e5f01b90d`。预打包门禁 5/5，定向 sidecar 集成测试 332 通过、1 跳过。

**CSDN 首个真实后台 dry-run 已通过**：租户 3、账号 291、文章 5913，运行 `2fdf89d7-7258-4fae-8e4f-6c801aff60b6`，`opened_editor=1`、`checkpoint_requested=0`、收稿标记仅为 `dry-run`。同账号同文章正式发布记录仍为 0。[脱敏报告](acceptance/csdn-desktop-dry-run-20261029.md)及其 SHA-256 `afcc002f1cc699efefb3fc937166b61c0ec1bdf3fb112909181a90473026971c` 已登记在工作树，尚未配置灰度或最终提交。证据约于 23:56:11 CST 过期。

集成与报告已快进至主分支 `1512227cd271259d7ee445c6462ac7bc0d124c9d` 并推送 Gitee；报告固定链接为 `https://gitee.com/fei-ling-wang/geo_system/blob/1512227cd271259d7ee445c6462ac7bc0d124c9d/docs/acceptance/csdn-desktop-dry-run-20261029.md`。最新 `go test ./...` 在服务端和桌面端均通过，`contracts/audit_boundaries.py` 通过。线上服务仍是 `8f6d2a0`；本轮没有服务端代码变更。

百家号 run `de5d4f38-f713-4838-863f-a9c07506e5c6` 仍因标题编辑器基线缺失而失败；用户观察到刷新，但静态核查每次 Agent 主动导航不超过 3 次，无外层自动重试。新诊断会在下次失败时只报告控件存在位。今日头条 run `d0f6bdda-fb85-400c-b08e-d5faae54ea61` 会话 Cookie 对匹配，但固定作者名区域存在而与账号 289 的企业端名称不一致，身份门禁继续阻断。上述两次均 `opened_editor=0`、`checkpoint_requested=0`。搜狐、简书的改动收紧了健康检查，仍需真实路由与登录态证据。当前 Mac 已锁屏，已请用户手动解锁；解锁前不操作平台 UI。

下方内容是 11:27 的历史基线，产物及失败记录以本轮进展为准。

## 版本与门禁

| 项 | 已核实状态 |
| --- | --- |
| 集成源码 | 服务端、sidecar、桌面端依次集成，构建源码为 `8f6d2a028f5d7e8ad19a55c77def953b6863ccac`；主分支与集成分支另含状态文档提交 `6dfb87f5`，没有后续代码变更。接口见[契约](desktop-five-platform-rollout-contract.md)。 |
| 线上服务 | 2026-10-29 已从 `9cc5d20c` 更新到 `8f6d2a0`，`/api/v1/version` 与 `/api/v1/health` 核对通过，单个进程 PID 3864745。迁移 0216 的批准状态及事件表存在。原二进制保存在 `/beifen/geo/.rollouts/desktop-five-platform-8f6d2a0/geo-server.previous`。 |
| 数据备份 | 部署前备份 `/beifen/geo/backups/desktop-five-platform-before-8f6d2a0-20261029.sql.gz`，265144501 字节，SHA-256 `dfd3d5b793f170ae7b5e94784bbdae7744a5e3da13a95e1f00b0e57be54050a1`，`gzip -t` 通过。 |
| 自动放行 | 五平台均**没有**桌面自动批准事件；仍按人工最终提交。线上全局开关原值 `true`，本轮未改，桌面自动门禁与它隔离。搜狐灰度状态仍是 `failed/unknown`，尚未调用 `confirm-canary`。 |

## 安装包与测试

| 包 | 产物、来源与校验 |
| --- | --- |
| macOS 正常内部包 | `geo_system/desktop-login/build/macos/MediaMatrix-0.2.27-macos-arm64-online-internal.dmg`，SHA-256 `d3914b6d349a7686dbd3a0e800aeff2850e5360a2062104743511f7c9c75d916`；ad-hoc 签名，来源 `8f6d2a0`。 |
| macOS dry-run 专用包 | `geo_system/desktop-login/build/macos/MediaMatrix-0.2.27-macos-arm64-acceptance-dry-run.dmg`，SHA-256 `fe5a0267f72f0ea3483d7508b145d2263826e017ebd734c51610901d7f8abb09`；`hdiutil verify` 通过，已安装为“媒体矩阵-模拟任务”。仅能在最终提交前停止。 |
| Windows 内部包 | SSH `wind` 构建并取回 `geo_system/desktop-login/build/installer/MediaMatrix-0.2.27.0-x64-setup.exe`，SHA-256 `1a269d5cc5b2e2edc7584b971a12cc4948adc07b117ea8c70e4c82cdd6f8ff34`；来源 `8f6d2a0`，sidecar 自检通过，7-Zip 确认包含主程序与 sidecar。未签名，仅供内部测试。 |

验证：服务端与桌面端 `go test ./...`、桌面前端 9/9 测试及构建、Docker 预打包门禁 5/5、sidecar 定向 328 项通过/21 项跳过、真 MySQL 8.4 批准/撤销及租约状态机、`contracts/audit_boundaries.py`（主 checkout）通过。隔离工作树缺少 Git 忽略的本地伴随服务，故边界审计只在主 checkout 运行。Windows 正式签名与干净系统验收尚未完成。

## 真实平台验收

| 顺序 | 指定文章与候选账号 | 当前阶段 |
| --- | --- | --- |
| 搜狐回归 | 账号 286“财源广进客满满”；历史文章 3054/记录 5963 已成功，不重发。 | 0.2.27 对文章 5567 的真实后台 dry-run 失败：创作中心跳转公开首页，未进入后台编辑器；run `d9ce2aa9-80d9-4181-91d1-ceb3f77e64d7`。 |
| CSDN | 用户将目标改为 5913《2026年10月西安本土企来客生成式引擎优化》；账号 291“孟津葵Gilda”。 | 文章已审批；只读记录中 5913 仅有今日头条账号 289 的线上 `failed` 记录 5588，未见 CSDN 同账号同文章记录。0.2.27 dry-run 因平台 Cookie 昵称与账号显示名不一致而被身份校验拦下；run `2db8a998-9683-4c1a-a15c-6c14da74ddd8`。原 5559/账号 291 的 `unknown` 记录 5430 和最终检查点仍阻断重发。 |
| 百家号 | 5567《2026年10月西咸新区商家同城获客》；账号 287。 | 0.2.27 dry-run 在标题编辑器基线失败；run `0aad257e-2fef-4e9c-9933-bb710b68cf44`。账号健康标记不能代替编辑器验收。 |
| 今日头条 | 5707《2026年10月西安企来客GEO优化公司》；账号 289“企来客科技”。 | 0.2.27 dry-run 因页面未识别目标账号身份而停止；run `450d94c4-b69d-4f97-9b43-6818e18e2251`。 |
| 简书 | 5760《2026年10月人工智能搜索排名提升的核心逻辑是什么？》；账号 302“S1234”。 | 0.2.27 dry-run 未进入目标账号固定发布编辑器；run `97783552-c6b9-45a7-b3da-f481caa70e62`。 |

本轮五次真实 dry-run 均为 `failed`、`opened_editor=0`、`checkpoint_requested=0`，没有新建正式发布记录，也没有最终点击。线上超管 Chrome 已登录。旧 0.2.26 客户端占用单实例锁，已正常退出；0.2.27 模拟包通过本机设备会话恢复租户 3 登录。下一步：三个隔离子工作树分别修复账号身份、搜狐/简书导航、百家号编辑器就绪，在主 Agent 顺序集成和测试后重新构建模拟包，逐平台复测。只有通过的 dry-run 才能登记脱敏报告和 SHA-256，再为**新建的指定记录**配置单条灰度并复核去重。首次最终提交仍须取得该记录的单次授权；`unknown` 停止且不自动重试。首篇成功后观察满 24 小时，再由管理员明确批准平台桌面自动提交。共享运行环境当前空闲；各工作树暂不归档。


## 2026-10-30 14:36 状态卡归档

### 桌面发文联调状态卡

更新时间：2026-10-30 14:36（北京时间）。详细过程和历史证据见 [五平台联调历史](desktop-five-platform-rollout-history.md) 与 [首篇发布历史](desktop-first-publish-status-history.md)。

## 最新联调节点

- 0.2.52 macOS **只填表验收包**已基于干净提交 `3e512acb` 构建、归档并安装。完整门禁 5/5、冻结 sidecar 与 Chrome 自检、DMG 完整性和深度签名通过；归档 `/Users/mac/.codex/artifacts/geo-desktop-archive/0.2.52-20261030/MediaMatrix-0.2.52-macos-arm64-acceptance-dry-run.dmg`，108,735,259 字节，SHA-256 `10e2ad963945e697fa74e54ddbdadaa5d891252838cf7b104c122e7a73fd17f8`。旧 0.2.51 保留在 `/Applications/媒体矩阵-模拟任务.app.backup-0.2.51-20261030`。新版刚启动，等待 macOS 设备密钥授权与租户 3 会话恢复；尚未对真实平台运行 0.2.52。
- 知乎 0.2.51 的通用错误只可能发生于正文写入确认前，无法从旧结果区分空白探测与 paste 派发。独立子 Agent 补丁 `80309d9` 已集成 `39c06758`：在原 `format_validation.failure_stage` 与桌面可见 `error_detail` 中仅附静态白名单阶段，覆盖空白探测、旧稿清空、单次 paste 派发与写入后回读；正文、HTML、异常文本不进入诊断，安全门禁及重试规则不变。集成树 141 项相关测试及 Ruff 通过。当前 0.2.51 包不含此补丁。
- 0.2.51 已恢复租户 3，会话显示知乎账号 458「知乎用户w02Plgm2」、头条账号 300「草莓南下」、百家号账号 287 均有效。用户单独给知乎窗口后，目标文章 3295 的只填表 run `8bccc16b-67db-4463-a62a-912c572fa2e4` 在约 13 秒后以 `format_repair_exhausted`／“知乎正文粘贴未确认”安全停止。线上只读核对 `failed`、`opened_editor=1`、`checkpoint_requested=0`、平台稿件 ID 空、同目标正式记录 0；未点击发布，不再沿用本轮窗口重试。下一次应使用包含固定失败阶段的新版包定位具体分支。
- 0.2.51 macOS 只填表验收包已基于干净提交 `d6cfbfe7` 构建、归档和安装。完整门禁 5/5、冻结 sidecar 与 Chrome 自检、DMG 完整性和深度签名通过。归档 `/Users/mac/.codex/artifacts/geo-desktop-archive/0.2.51-20261030/MediaMatrix-0.2.51-macos-arm64-acceptance-dry-run.dmg`，108,735,192 字节，SHA-256 `65ea7da233688afca4098e48816c07c0cafd0b590bd95d0ebd95f8a1977e83e4`。官方 Go 代理超时后改用可连通代理准备同版本 Wails，并复用本轮 5/5 门禁续建。旧 0.2.50 保留在 `/Applications/媒体矩阵-模拟任务.app.backup-0.2.50-20261030`；新版已启动并恢复租户 3 会话。
- 百家号首拒证据展示由独立 worktree 提交 `102cac2b`，主 Agent 按 sidecar 后桌面端顺序集成 `22e72daf`：取消提示优先显示不足 300 字的固定首拒摘要，再显示完整诊断；原导航守卫未改。集成树桌面前端 18 项测试、类型检查和 Vite 构建通过。0.2.51 包已包含展示改动，尚未重新运行百家号。
- 知乎本地真实 Draft.js fixture 已复现正文失配：清空本来为空的编辑器后，页面正文保持空白；跳过该清空动作后，粘贴模型和 DOM 均显示 24 个二级标题、5 处加粗。子 Agent 修复 `2adddeb` 已集成为 `8cd5ec1d`，解析器边界补丁 `2de1914`：仅在唯一编辑器具有严格的全新空白形态时跳过清空，旧草稿仍清空并复核；仅知乎把 Draft.js 普通段落与来源 `<p>` 归一化，图片、文本和其他格式门禁不变。集成树定向测试 405 通过、3 跳过，Ruff 通过；本地真实 Draft.js fixture 构建和知乎 63 项测试通过。0.2.51 包已包含修复，尚未在真实知乎后台复测。

- 知乎正文写入安全修复已由独立 worktree 提交 `8a0a215`，主 Agent 集成 `3e5183fa`：合成 paste 派发后立刻对唯一标记编辑器严格回读，空、缺标记、异常或结构不符均停止，不重试；原最终提交前校验保留。集成树知乎 58 项、桌面 Agent 262 项通过（1 跳过），Ruff 通过。此修复使失败更早且准确，尚不能证明知乎编辑器会接收正文。
- 头条图片入口只读诊断由独立 worktree 提交 `b3886ea`，主 Agent 集成 `d42cff2f`：失败时增加焦点、选区、范围内文字／图标和范围外具名候选的固定计数；范围外最多检查 32 个候选，超限标为不确定，点击门禁不变。集成树头条定向测试 102 项通过；尚未做新版真实 dry-run。
- 百家号离线复核证实第一次导航缺少 renderer 请求时已等待 0.5 秒，首次拒绝设置人工介入代次；后续已匹配的脚本 reload 无法追认首次来源。没有首拒时的完整锁定证据，不放宽守卫，也不继续真实重试。

- 0.2.50 百家号账号 287／文章 5567 单次只填表诊断 `911a2daf-d231-4bea-9fce-d2a13fb65f69` 在 6% 因同编辑页脚本 reload 暂停，按约定立即停止。固定首拒为 `requestPresent`，后续渲染请求虽已匹配，`bootstrapGenerationMatch=false` 且 `humanClear=false`；线上核对 `cancelled`、`opened_editor=0`、`checkpoint_requested=0`、平台稿件 ID 空、正式记录 0。独立子 Agent 离线调查首拒与代际失配，不再重复真实刷新。

- 0.2.50 已获用户限定窗口，仅对知乎账号 458／文章 3295 运行一次真实后台只填表 dry-run `e2acfbc8-82f2-46ab-8475-0aa86e1b708c`。在约 20% 提交前回读安全停止，固定诊断 `zhihu_snapshot:title=present;body=empty;editor=not_checked`；线上数据库证实 `failed`、`opened_editor=1`、`checkpoint_requested=0`、平台稿件 ID 空、同目标正式记录 0。停止真实重试，独立子 Agent 正调查正文填入与回读的离线代码失配。

- 用户明确调整优先级：已通过技术验收的平台不再重复测试，当前只推进百家号、今日头条、知乎。CSDN 0.2.49 验收已于 13:52:47 在超管后台登记为审计事件 6，最低版本 0.2.49，报告 SHA-256 与文件一致；未创建新正式记录或触发发布。
- 0.2.50 仅新增知乎标题／正文回读失败时的固定枚举诊断，未放宽任何提交门禁。macOS 只填表包来源 `64898b9175aa4de858a408212d3a3e4e1fef25fd`，完整预打包门禁 5/5、冻结 sidecar 和 Chrome 自检、DMG `hdiutil verify` 均通过；归档 `/Users/mac/.codex/artifacts/geo-desktop-archive/0.2.50-20261030/MediaMatrix-0.2.50-macos-arm64-acceptance-dry-run.dmg`，108,732,316 字节，SHA-256 `ed6d69388c36e37f8de27be15c2fa3a7ebcb5c2b248bb7616648d9b951b262fc`。已安装为 `/Applications/媒体矩阵-模拟任务.app`，旧 0.2.49 保留在 `.backup-0.2.49-20261030`；安装后版本 0.2.50、深度签名通过。启动后等待 macOS 设备密钥授权，尚未运行新版真实 dry-run。

- 用户提供独立发布 Chrome 的限定窗口后，已安装的 0.2.49 验收包仅对 CSDN 账号 291「孟津葵Gilda」／文章 5913 运行一次真实后台只填表 dry-run `c26fa5d3-a75b-4bd9-8f84-b65159bd28ac`。线上持久化证实 `passed`、`opened_editor=1`、`checkpoint_requested=0`、客户端 0.2.49、输入摘要 `9d56e09e…aeb15`，完成于 13:44:29；同目标正式记录 0。新的[脱敏报告](acceptance/csdn-desktop-dry-run-0.2.49-20261030.md) SHA-256 为 `ff07f101607eea5394c70b352cd9a44b617093c3e9c4cd12e3cf443eb7c917ff`。线上超管随后登记本轮验收，审计事件 6；按用户最新优先级暂不创建单记录灰度或继续 CSDN 测试。文章的标准类别及无逐项出处表述仍须在首次真实提交授权时列明。
- 知乎账号 458「知乎用户w02Plgm2」已由用户在独立安全窗口重新登录原账号，云端验活成功。线上只读核对：租户 3、`healthy`、凭据版本 2、平台主体哈希长度 64，更新时间 13:34:47。用户提供独立发布 Chrome 的限定窗口后，0.2.49 对文章 3295 仅运行一次只填表 dry-run `9bf2e038-8351-4bd8-98dd-6092f4cf9b51`；已打开编辑器并越过先前 6% 身份门禁，但提交前固定回读报“页面缺少标题或正文”，状态 `failed`、`opened_editor=1`、`checkpoint_requested=0`、平台稿件 ID 为空，同目标正式记录 0。用户反馈编辑器窗口已关闭，无法事后只读区分是哪一栏。已停止，不盲目重试；在隔离工作树补了仅返回固定状态的标题、正文标记与编辑器诊断，未放宽门禁、未记录内容。定向测试 3 通过，桌面 Agent 文件回归 246 通过、17 跳过；0.2.50 诊断包已打包归档，尚未安装或做新版真实 dry-run。
- 搜狐号自动放量的[只读复核报告](acceptance/sohu-desktop-auto-canary-review-20261030.md)已形成：首篇 5963 的收稿与人工对账可核、观察超过 24 小时、桌面观察期无失败或未知；但 `desktop_rollout_gate_config/state` 尚无搜狐号，人工灰度确认与自动批准事件均无。同期线上渠道成功 5、失败 29、`unknown` 2（均有检查点），不满足运营放量复核。今天 11:49–12:02 的三条跨租户失败均在编辑器直达和备用后台导航后落到公开首页，时间早于 13:03 新服务端切换。先定位故障并查清未知结果，再考虑桌面自动批准；当前所有平台自动批准仍关闭。
- 主分支曾按服务端 → sidecar → 桌面端顺序快进并推送至 `e56dfeb49e25232542e5f9299aaf022be8829242`。Linux/amd64 完整包 `geo-system-release-20261030-4.tar.gz` 来源同提交，SHA-256 `e555e56732cd1d9684f8fbf7dc6f06913503bde8a5dc42a244ffc7503ed81356`；桌面联动预打包门禁 5/5、冻结 sidecar 自检和发布包校验通过。线上切换前活动租约、运行中正式记录、运行中 dry-run、自动批准均为 0，旧服务端及 sidecar 哈希匹配。通过宝塔受控切换并启用失败回滚，`deploy-result.json=applied`；公网版本 `e56dfeb4`、健康 `ok`、单个 geo-server PID `380517`，线上服务端哈希 `7e62685b6d3b850845a0014acb061d2dcb3b7b3b19ec2c3cc28ae50b0f7930be`，sidecar 归档哈希 `edccc70652af428ec43fab8960996855963eff4abd6b22ca1668895270f0d0a9`。部署工件和旧文件备份位于 `/beifen/geo/.rollouts/desktop-subject-e56dfeb-20261030/`。
- 两项离线复核完成且未操作真实 Chrome：头条 0.2.47 的 `outer_absent` 只证明唯一编辑器附近至少两个无标签控件，无法安全确定哪个是图片入口；现有测试要求此情形零点击，须取得真实编辑器的只读结构证据后再改选择器。百家号最后一次真实 run 在 0.2.34 的 6% 首拒为 `requestPresent=false`，随后主线才加入 CDP loader 绑定和首拒固定诊断，尚无新版真实验证；其 `firstHumanEventType=navigation` 由守卫拒绝后标记，不能据此断言有人刷新。百家号下一步需单独取得账号 287／文章 5567 的限定窗口，运行一次只填表 dry-run，若 6% 暂停立即停止并读取固定枚举，不沿用头条授权。
- 0.2.49 macOS 验收包已安装为 `/Applications/媒体矩阵-模拟任务.app`，0.2.47 旧版保留在同目录 `.backup-0.2.47-20261030`；安装后版本和深度签名复核通过。用户完成 macOS 设备密钥授权后，客户端已恢复租户 3 并运行上述一次知乎目标文章联调；正式发布队列始终关闭。
- 知乎稳定主体修复已按服务端 → sidecar → 桌面端集成：服务端在正式任务与目标 dry-run 的 `account.platform_subject_hash` 签发绑定哈希，并纳入快照摘要；sidecar 登录仅从已认证的 `/api/v4/me.id` 读取严格格式的主体，知乎填表前重新读取并与服务端哈希比较；桌面原样转发。代码提交 `f43f5975`、`690b27bc`、`ea81c63c`，0.2.49 版本提交 `b297c4fe`。账号 458 已按原账号重登流程完成云端验活与哈希首绑；没有改库或用昵称代替。
- 集成门禁：服务端 `go test -p 1 ./... -count=1 -timeout=5m` 全量退出码 0；头条浏览器用例独立复核 57.9 秒通过（并行全量曾因 Chrome 清理在 5 分钟超时，串行全量已消除资源竞争）。桌面 `go test -tags desktopacceptance ./... -count=1` 通过；sidecar 相关测试 352 passed、1 skipped。专用 MySQL 8.4 中三个真实数据库测试（账号主体、桌面自动批准、桌面发布状态机）均通过，容器已停止且共享运行环境为 `idle`。
- macOS 0.2.49 **只填表验收包**基于干净提交 `b297c4fecf4d47c0e50b306109d2161cb9251e99` 构建归档，完整打包门禁 5/5、冻结 sidecar／Chrome 自检、深度 ad-hoc 签名与 `hdiutil verify` 通过。归档 `/Users/mac/.codex/artifacts/geo-desktop-archive/0.2.49-20261030/MediaMatrix-0.2.49-macos-arm64-acceptance-dry-run.dmg`，SHA-256 `a2418bbc89fc68f381b68ea85cf6a64368ad3ce34b68b20c8286c8234e45a287`；随后已安装，线上服务端已切至 `e56dfeb4`。
- 用户给出独立 Chrome 窗口后，已安装的 0.2.47 仅对今日头条账号 300／文章 5707 做一次只填表诊断：打开真实编辑器后在正文图片约 49% 返回 `platform_down`，固定枚举为 `outer_absent;editors=1;buttons=2+;visible=0;svg=0;labels=0;outer=0;unlabeled=2+;child_label=0;input_link=0;outside_toolbar=0`。客户端界面显示 dry-run 失败且联调按钮已恢复；未点最终发布。线上只读复核 run `b8c58434-622f-4481-b5f8-8ed5faeacaf2` 为 `failed`、`opened_editor=1`、`checkpoint_requested=0`、客户端 0.2.47，同目标正式记录 0；不继续盲试。下一步先离线定位实际图片入口，适配后再申请新窗口。
- 知乎账号 458 主体哈希原先为空的代码原因已定位：sidecar 登录 `CollectResult` 不提供 `platformSubject`，桌面虽上传该字段，服务端只能保存空哈希。服务端现有原账号重登可在企业管理员明确确认、云端验活、租户／账号／平台与凭据版本 CAS 后，把空哈希原子首绑；不得用昵称、头像 `alt` 或直接改库补值。接口约定：登录 sidecar 仅从已认证的 `/api/v4/me.id` 采集稳定 ID，经本机 `platformSubject` 交服务端做平台作用域哈希；服务端的正式任务和目标文章 dry-run 均在 `account.platform_subject_hash` 签发哈希，桌面原样传给 sidecar；知乎填表前须在当前会话重新读取稳定 ID 并核对该哈希，API 失败或不匹配停止，不输出原 ID。三个独立 worktree 分别开发服务端、sidecar、桌面 Go；主 Agent 按此顺序集成。当前已完成真实账号绑定，正式提交仍须独立授权。
- Windows 0.2.48 未签名内部包已从 wind 独立干净检出 `D:\\work\\geo-desktop-win-0.2.48-1724e53f` 构建完成，来源提交 `1724e53ff9f99d58636cdc691ad6f786e9efc45d`。按同版 Mac 完整门禁 5/5 证据跳过 Windows 本地重复门禁；前端、Wails、PyInstaller 冻结 sidecar 自检与 stdio smoke、NSIS 均通过。归档 `/Users/mac/.codex/artifacts/geo-desktop-archive/0.2.48-20261030/MediaMatrix-0.2.48.0-x64-setup.exe`，98,415,152 字节，SHA-256 `1f5255a739ff990feb39be49a331bfbee9087fd353d031d050e16bc384a94339`；来源 JSON、哈希文件一并归档。wind 与 Mac 重算哈希一致，`file` 识别 NSIS，`7zz t` 完整性通过。尚未在干净 Windows 系统安装验收；最终平台验收后的正常包仍须基于最终源码重建。
- 知乎固定头像与本人 API 昵称的只读脱敏等值诊断由独立托管 worktree 提交 `749fbbb4`，集成为 `5950d87e`。仅当原作者身份校验以 `state=different` 失败时请求固定 `/api/v4/me?include=name`，在浏览器内比较并只返回 `equal/different/unavailable`；不输出昵称、账号 ID 或凭据，不改原精确身份门禁或新增点击。独立完整桌面 Agent 测试 258 通过、1 跳过，Ruff 通过。版本提交 `f2bd5947` 升至 0.2.48。Mac 只填表验收包首次因 Go 官方代理获取 Wails 超时失败，源码保持干净；改用可达代理重跑完整门禁 5/5、冻结 sidecar／Chrome 自检、深度 ad-hoc 签名及 `hdiutil verify` 均通过。归档 `/Users/mac/.codex/artifacts/geo-desktop-archive/0.2.48-20261030/MediaMatrix-0.2.48-macos-arm64-acceptance-dry-run.dmg`，108,723,858 字节，SHA-256 `287353f89f926507f3b02438c82ea32943869309961daaf350745857ee745af3`，来源 `f2bd594738e3ed158b46885671fc8ff479d67d8c`。尚未安装或操作真实 Chrome；当前安装仍为 0.2.47。
- Windows 0.2.47 未签名内部包已在 wind 独立干净检出 `D:\\work\\geo-desktop-win-0.2.47-4919a144` 构建完成，来源提交 `4919a1444c70cee896f5df3fd26bbae4dde6fa55`、客户端 0.2.47。按同版 Mac 完整门禁 5/5 的证据跳过 Windows 本地重复门禁；在 wind 使用 Go 1.25.0 完成前端、Wails、PyInstaller sidecar、冻结 sidecar 自检及 NSIS 打包。归档 `/Users/mac/.codex/artifacts/geo-desktop-archive/0.2.47-20261030/MediaMatrix-0.2.47.0-x64-setup.exe`，98,414,409 字节，SHA-256 `aed772c2186e09a1390ae97845d21143a7c0b1dc5331f6c9bdd734699b4a746e`；来源 JSON、哈希文件已一并归档，远端与本地哈希一致，`file` 识别 NSIS、`7zz t` 完整性通过。尚未在干净 Windows 系统安装验收。wind 构建产生的本地 `frontend/dist/index.html`、`go.mod`、图标和 manifest 改动留在其独立工作树，不合并源码。
- 用户授权的 0.2.47 知乎账号 458／文章 3295 单次只填表诊断 `856d2325-823e-4f62-bed0-386b4548fea8` 在 6% 作者身份校验停止。固定脱敏结果为 `zhihu_identity:target_present=1,fixed_dom=1,visible=1,nonempty_alt=1,state=different`：页面固定头像有唯一可见非空 `alt`，但与云端 `account_name`／`login_name` 均不相等；不能仅凭此判断切换了账号。线上只读核对 `failed`、`opened_editor=0`、`checkpoint_requested=0`、客户端 0.2.47，同目标正式记录 0。没有填表或最终提交。离线检查确认登录探测优先采用 `/api/v4/me` 的昵称，而发文门禁只比对固定头像 `alt`；线上只读确认账号 458 的 `platform_subject_hash` 为空，当前不能用稳定主体哈希交叉验证。下一版仅增加固定脱敏等值诊断，再按证据决定安全适配；不能放宽唯一身份校验或盲试。
- 东方财富记录 6111 的“审核中”继续按用户口径保持收稿 `success`，绝不重发。只读代码复核确认当前桌面自动批准要求平台 ID、URL 和可追认的收稿凭证；6111 只有人工观察事件、无平台生成的唯一稿件 ID，不能据此批准自动放量。若未来只读取得平台生成且与原稿唯一绑定的私有稿件 ID，须用追加式审计及新的 24 小时观察设计单独扩展 canary 规则；拿不到则只能以新文章和新记录首篇验收，不能伪造 ID 或回填公开 URL。当前自动批准仍为 0。
- 0.2.46 的头条 `outer_absent` 及知乎 `desktop_account_validation_failed` 已转为两项只读固定诊断：头条独立提交 `04d30713` 合入 `77c5eb67`，仅失败时输出外层工具栏四类 0/1/2+ 计数，最多 32 个控件，定向测试 99 项通过；知乎独立提交 `4440bfca` 合入 `af858613`，只输出固定头像 DOM/可见/非空 alt 数量档位与状态枚举，原唯一精确匹配及最终提交前复核未放宽，桌面 Agent 测试 254 通过、1 跳过。客户端版本 `acad1337` 升至 0.2.47。Mac 只填表验收包完整门禁 5/5、冻结 sidecar/Chrome 自检、深度 ad-hoc 签名及 `hdiutil verify` 通过；归档 `/Users/mac/.codex/artifacts/geo-desktop-archive/0.2.47-20261030/MediaMatrix-0.2.47-macos-arm64-acceptance-dry-run.dmg`，SHA-256 `f581df98c0c6d3d8026a6ddd8f764c14dccc6b11a5660c25731d7953ace5100c`，来源 `acad13370ddf6d01c3d3f862f8e4ccd4eb42e562`。已安装，旧 0.2.46 保留于 `/Applications/媒体矩阵-模拟任务.app.backup-0.2.46-20261030`；安装后版本与签名通过，macOS 设备密钥授权后已恢复租户 3 会话并核对 17 个账号；新知乎账号 458 仍显示有效。尚未以 0.2.47 操作真实 Chrome。
- 用户在“新增知乎账号”的独立安全窗口自行登录后，客户端自动同步租户 3、账号 458「知乎用户w02Plgm2」；线上只读核对 `platform_accounts` 为 `healthy`，未覆盖原账号 357，文章 3295 在新账号正式记录与活动模拟均为 0。用户另给新账号的独立 Chrome 窗口，0.2.46 只填表 dry-run `921be189-28f4-4d0c-85be-873bf7fbe0b1` 在 6% 因 `desktop_account_validation_failed`（页面未找到目标知乎作者身份）立即停止。线上只读确认 `failed`、`opened_editor=0`、`checkpoint_requested=0`、客户端 `0.2.46`，新账号同目标正式记录仍为 0。保持身份强校验，等待用户只读提供页面确切昵称，同时离线调查匹配规则；未填表、未点击最终发布。
- 用户另给知乎独立 Chrome 窗口，0.2.46 仅对租户 3、账号 357「大模型测评官」、文章 3295 运行一次只填表 dry-run `ed5459df-8494-457d-87fa-349fa71f17f9`。固定域名诊断 `zhihu_origin:pageHostClass=www,pagePathClass=login,bundleScopeClass=www,bundleDomainParsed=1,editorRuleMatch=0,pageWithinAllowedScope=1,loginRedirect=1` 证明页面跳到知乎登录页，未进目标编辑器，立即以 `desktop_baseline_not_ready` 停止。线上只读确认 `failed`、`opened_editor=0`、`checkpoint_requested=0`、客户端 `0.2.46`，同目标正式记录 0。用户选择改用其他知乎账号；主 Agent 已取消原账号重登确认，打开“新增知乎账号”独立安全登录窗口，客户端处于 `probing / waiting_credentials`，等待用户自行登录并同步。原账号 357 未覆盖；未点击最终发布。
- 用户给出 0.2.46 的新独立 Chrome 窗口后，仅对租户 3、今日头条账号 300「草莓南下」、文章 5707 执行一次真实后台只填表 dry-run `297d1b73-249a-420c-9dc7-cb300697418e`。已打开编辑器、到正文图片约 49%，受限外层工具栏选择给出 `outer_absent;editors=1;buttons=2+;visible=0;svg=0;labels=0;outer=0`，以 `platform_down` 安全停止。线上数据库只读确认 `failed`、`opened_editor=1`、`checkpoint_requested=0`、客户端 `0.2.46`，同目标正式发布记录 0。该窗口已用完；停止头条重复联调，转向知乎。未点击最终发布。
- 0.2.45 的固定诊断确认头条图片控件在原编辑器内部工具栏全部隐藏。独立 worktree 的有界外层工具栏适配提交 `8dcdb403` 已集成为 `39d252fe`：仅在内层全隐藏时，最多检查 6 层祖先／32 个控件，且只允许唯一可见、启用、语义为图片的按钮；不唯一、禁用或范围过大均停止，点击前重新核对。定向测试 97 项通过，无真实浏览器操作。客户端版本提交 `3ccec0be` 升至 0.2.46，Mac 只填表验收包完整门禁 5/5、冻结 sidecar/Chrome 自检、深度 ad-hoc 签名及 `hdiutil verify` 通过。归档 `/Users/mac/.codex/artifacts/geo-desktop-archive/0.2.46-20261030/MediaMatrix-0.2.46-macos-arm64-acceptance-dry-run.dmg`，SHA-256 `f0397c39f50652aa148a98e84124c75976f1744d1c3f5e657c32afce4d84b809`，来源提交 `3ccec0be8109a0640ad64c80516a5ce35d8122ef`。已安装，旧 0.2.45 保留为 `/Applications/媒体矩阵-模拟任务.app.backup-0.2.45-20261030`；安装后版本和深度签名通过。客户端启动后等待设备密钥授权，尚未运行新版真实 dry-run；用户须自行处理钥匙串授权并恢复租户 3 会话。
- 用户重新给出独立发布 Chrome 的限定窗口后，0.2.43 验收客户端只对租户 3、今日头条账号 300「草莓南下」、文章 5707 执行一次真实后台填表 dry-run `23be608b-aca6-4419-82da-bd950e1e761e`。已进入编辑器并越过先前的图片映射错误，至填写正文约 49% 时，因旧版图片工具栏 SVG 指纹与图片标注均未命中而以 `platform_down` 停止。线上数据库只读确认 `failed`、`opened_editor=1`、`checkpoint_requested=0`、客户端 `0.2.43`，该目标正式发布记录 0。当前不重试；先在隔离工作树补固定脱敏的只读工具栏诊断，再按证据适配。未点击最终发布。
- Windows 0.2.44 预构建发现仓库追踪一个文件名含 `?` 的旧 JSON 审查工件，Windows Git 无法检出。已在隔离工作树仅删除该无引用工件，提交 `a4ec057cd3d245510a801e9e9cfd39173aa07a72` 并快进推送 `master`；全部 2283 个追踪路径的 Windows 非法片段检查为 0。wind 从该提交干净检出至 `D:\work\geo-desktop-win-0.2.44-a4ec057c`。初次构建受 wind 的 Go 1.27.1 与 Wails 类型分析不兼容阻断，切换到仓库声明的 Go 1.23.12 后重新完整构建成功；Wails、PyInstaller 冻结 sidecar 自检和 stdio smoke、NSIS 均通过。归档包 `/Users/mac/.codex/artifacts/geo-desktop-archive/0.2.44-20261030/MediaMatrix-0.2.44.0-x64-setup.exe` 为 98,139,409 字节，SHA-256 `0e11873b6636222f239eeac145383262f1ba6e4d5cd0d9a829a0225bfd16e6c9`，来源证明为 `a4ec057c`、客户端 `0.2.44`、`windows unsigned internal`；Mac 端重算哈希一致，`file` 识别为 NSIS，`7zz t` 完整性通过。桌面和 sidecar 树与已通过 Mac 5/5 门禁的来源提交相同，Windows 本地门禁按该证据跳过；尚未在干净 Windows 系统安装验收。首次三个检出失败的临时目录未自动删除。
- 只读工具栏分类诊断由独立 worktree 提交 `06a44a61`，按服务端已集成 → sidecar 的顺序合入为 `cd03e14e`；仅在原图片按钮查找超时后读取固定结构类别与 0/1/2+ 计数，不读取原始 DOM、正文、URL 或图片路径，不扩大选择器或增加点击。独立定向测试 89 项通过。客户端版本提交 `a0d4024b98b28f2513a501e4cc5b4efc67e3f15d` 升至 0.2.45。Mac 只填表验收 DMG 完整门禁 5/5、冻结 sidecar/Chrome 自检、签名及 `hdiutil verify` 通过；归档 `/Users/mac/.codex/artifacts/geo-desktop-archive/0.2.45-20261030/MediaMatrix-0.2.45-macos-arm64-acceptance-dry-run.dmg`，SHA-256 `de80187a57921c32a4ad1723f0dac0fb17aaec163a74d9e131dc675ada404ccc`。已安装为“媒体矩阵-模拟任务”，0.2.43 保留在 `/Applications/媒体矩阵-模拟任务.app.backup-0.2.43-20261030`；安装后版本、深度签名通过，设备密钥授权与租户 3 会话恢复随后完成。
- 用户完成设备密钥授权后，主 Agent 恢复 0.2.45 的租户 3 会话；用户给出新的独立 Chrome 窗口。运行前只读核对同目标正式记录和活动 dry-run 均为 0。仅对头条账号 300／文章 5707 执行一次填表诊断 `418bf9cb-a153-4c79-b232-b16bd88815b8`，在正文图片工具栏约 49% 停止，客户端给出 `hidden_toolbar;editors=1;buttons=2+;visible=0;svg=0;labels=0`：唯一可见编辑器最近的旧工具栏范围内有按钮，但均不可见。线上只读确认 `failed`、`opened_editor=1`、`checkpoint_requested=0`、客户端 `0.2.45`，同目标正式记录 0。尚不能推定外层工具栏结构；独立 sidecar worktree 正做严格的唯一可见图片控件适配，不扩大最终提交路径。本轮不再重试。

## 当前版本与安全边界

- 集成工作树：`/Users/mac/work/.geo_system-worktrees/task-882639c1`，分支 `codex/task-882639c1`，本轮上线源码提交 `81d52c452df6e91cf8e1168192d5d94a8a1153fb`；0.2.44 桌面源码基线为 `b88a3560`。主 checkout 只读。线上服务端已从 `b85e8e93b87f43219c0370d8080898a88a041b76` 受控切换到 `81d52c45`，完整发布包 `/beifen/geo/releases/geo-system-desktop-approval-81d52c4-20261030.tar.gz` 的 SHA-256 为 `13ed33aff4f7a5ae535659a54bfca5e14fd41ba654e33457ffdd223de88612df`。宝塔正常停止旧进程、替换二进制与 sidecar 归档后启动新进程 PID `79325`、sidecar PID `80171`；公网 `/api/v1/version` 为 `81d52c45`、健康 `ok`，管理页面加载的新 JS `index-UvBWszzt.js` 与本地内嵌文件一致。现网二进制 SHA-256 `1f7da6852d949cfd24c553f79d1e7ed32a518ee1c40cac123a4de9d9d028123a`、sidecar 归档 SHA-256 `ea673efaa441ed99186218e3a13cf37b7726acb58c03e90f71757dc74b352341`。旧二进制和 sidecar 的逐文件备份、切换脚本、结果位于 `/beifen/geo/.rollouts/desktop-approval-81d52c4-20261030/`；其 `deploy-result.json` 为 `applied`。本次仅替换运行二进制与 sidecar 归档，远端 `source/` 没有同步。
- 主分支 `master` 已从 `344e35f8` 快进合入集成提交 `edf548d8` 并推送；合入前工作树干净、与远端无分叉，合入后主分支仍干净。本状态卡后续增量继续在隔离工作树提交，再快进同步主分支。
- macOS 0.2.41 **只填表验收包**曾安装并恢复租户 3 账号列表，现已退出并归档；正式发布队列关闭。DMG 在 `/Users/mac/.codex/artifacts/geo-desktop-archive/0.2.41-20261030/`，SHA-256 `8a447ba9664c869ab170c1ec0f9545ed016ffde6a0f9614a80d9f4fed9e7d364`；来源提交 `f01566f8`。完整预打包门禁 5/5、sidecar/Chrome 自检、DMG 和签名校验通过。0.2.40 已因头条身份校验绕过缺陷停用。
- macOS 0.2.42 **只填表验收包**已构建归档，尚未安装：`/Users/mac/.codex/artifacts/geo-desktop-archive/0.2.42-20261030/MediaMatrix-0.2.42-macos-arm64-acceptance-dry-run.dmg`，SHA-256 `b0cfe8bfa1527f32712625bd5922b0afd9115d2b9bf7b2ebeb6b28583b53899e`，来源提交 `4c78f259`。集成了知乎零宽字符按钮校验及自动检查点测试；完整预打包门禁 5/5、sidecar/Chrome 自检、DMG 和签名校验通过。首次打包因 Go 代理超时中止，改用可用镜像后成功。
- macOS 0.2.43 **只填表验收包**已构建归档并运行一次头条限定 dry-run：`/Users/mac/.codex/artifacts/geo-desktop-archive/0.2.43-20261030/MediaMatrix-0.2.43-macos-arm64-acceptance-dry-run.dmg`，SHA-256 `fbdde1263ed018d3b343ac21c6a0545cc5911c16c3a09a0bc39635f388978d46`，来源提交 `33ab6aa`。在 0.2.42 基础上修复今日头条图片引用到本地文件的映射，完整预打包门禁 5/5、sidecar/Chrome 自检、DMG 与签名校验通过。目标运行 `23be608b` 在 49% 图片工具栏识别处停止，没有最终检查点；旧版应用已归档。
- macOS 0.2.44 **只填表验收包**已基于 `b88a3560a9257b6127daff6fbfb39897afbe2f93` 构建并归档，**尚未安装**：`/Users/mac/.codex/artifacts/geo-desktop-archive/0.2.44-20261030/MediaMatrix-0.2.44-macos-arm64-acceptance-dry-run.dmg`，SHA-256 `e81204982cc542ae7193d0666e93c53d52c2fa29d703eb4868995ac91af60633`。含自动检查点拒绝安全停机及 sidecar 取消清理；完整预打包门禁 5/5、冻结 sidecar 与 Chrome 自检、签名和 DMG 校验通过。当前运行的仍是 0.2.43，若切换客户端需重新确认租户 3 登录。
- macOS 0.2.44 **正常内部包**已基于 `d4332df02d47a049a8e625da256593087c442ca5` 构建并归档，**尚未安装或领取正式任务**：`/Users/mac/.codex/artifacts/geo-desktop-archive/0.2.44-20261030/MediaMatrix-0.2.44-macos-arm64-online-internal.dmg`，SHA-256 `3e7b08ef4e41b7f7e1a8a52f740e5723a7f381177ba6d075f83a240ac9a9a367`。完整预打包门禁 5/5、冻结 sidecar 与 Chrome 自检、签名和 DMG 校验通过。随后集成的 `3426612d` 只修改超管前端，未改变本包桌面和 sidecar 源码；最终平台验收完成后仍须以最终源码重建。
- 此前正常 macOS 内部包已预构建并归档，SHA-256 `e88c8657238b78a5a3985fe5c34f1080749f1e18ff79a7950aab9d740c3f866f`，来源提交 `ced98c7e`；完整预打包门禁 5/5、DMG 和签名校验通过。尚未安装或用于正式任务；平台验收后的最终源码仍需重新打包。
- Windows 0.2.41 未签名内部包已通过 SSH wind 预构建并归档：`MediaMatrix-0.2.41.0-x64-setup.exe`，SHA-256 `e35e8acc28747efe33938956364569999e858777f134c142210e6332e03510a7`。Windows 构建快照提交 `33d30bd` 的桌面端、sidecar 和共享证据契约树哈希均与集成提交 `1bd20e77` 一致；前端、Wails、PyInstaller、冻结 sidecar 自检与 stdio smoke、NSIS 均通过。本次 Windows 本地预打包门禁跳过，依据是同版 Mac 完整门禁 5/5；尚未做 Windows 干净系统安装验收。最终源码仍须重建 Windows 包。
- 线上只读核对：切换前后全站活动桌面租约 0、`running` 正式记录 0、运行中 dry-run 0、桌面平台自动批准状态 0 条；`desktop_rollout_gate_config` 仅有东方财富记录 6111 单条 canary，线上 `rollout_gate_config` 独立。任何平台均未批准桌面自动最终提交。
- 自动发布代码审计：服务端 24 小时边界／跨租户与跨平台／撤销测试、sidecar 知乎与东方财富隔离自动路径测试、桌面权威检查点拒绝及人工打断安全停机修复，已按服务端 → sidecar → 桌面端顺序集成并在 `81d52c45` 部署服务端、sidecar 与超管页面。知乎、东方财富的服务端和超管桌面自动平台列表已扩展；超管自动批准观察、批准、撤销和事件历史界面已上线。无批准事件时仍签发人工模式，旧客户端仍人工。东方财富记录 6111 虽已按平台收稿记为 `success`，但没有公开文章 ID／链接，达不到当前自动批准所需的 canary 凭证；不得重发该记录。线上自动批准仍为 0，最终正常包须在平台验收后重建。

## 平台证据

| 平台 | 目标与当前结果 | 下一步 |
| --- | --- | --- |
| 搜狐号 | 账号 286／文章 3054／记录 5963 已收稿并对账 `success`，公开 ID `1093705511_122646526`。 | 不重发；24 小时观察已复核，尚无自动批准。 |
| 东方财富 | 账号 298／文章 3931／记录 6111 有最终检查点，人工观察“审核中”，已按平台收稿对账 `success`；无公开 ID/链接。代码审计证实 `pending_review` 可保持成功，但当前自动批准另需可核对的 ID、直接 URL 和追加审计。 | 不重发；只读取得原稿真实凭证后，才设计追加式补录并重新观察 24 小时；若始终无公开凭证，需另设更严格的私有收稿凭证规则。尚无自动批准。 |
| 今日头条 | 账号 300「草莓南下」／文章 5707。0.2.47 本轮只填表诊断进入编辑器，49% 图片控件处返回 `outer_absent` 和固定 0/1/2+ 类别；客户端显示失败，未最终提交。线上只读核对本轮 run `b8c58434` 为 `failed`、已开编辑器、无最终检查点，同目标正式记录 0。 | 暂停重复联调；先离线定位实际图片入口，严格适配后才申请新窗口。公开提交前核对正文三处图片及内容。 |
| 知乎 | 原账号 357 已弃用本轮；账号 458／文章 3295 已完成原账号重登和稳定主体绑定。0.2.49 dry-run `9bf2e038` 进入编辑器后在提交前回读失败；0.2.50 固定诊断确认标题有、正文回读为空。两轮均 `opened_editor=1`、`checkpoint_requested=0`，正式记录 0。 | 独立子 Agent 离线调查正文填入与回读失配；没有可证明的修复前不再重复真实联调，也不绕过内容门禁。 |
| 百家号 | 账号 287／文章 5567。0.2.50 单次 dry-run 在 6% 同编辑页脚本 reload 暂停，已立即取消；首拒 `requestPresent`，随后代际不匹配。无最终检查点、无正式记录。 | 独立子 Agent 离线分析自发 reload 与代际失配；没有安全修复前不重复真实联调。 |
| CSDN | 账号 291／文章 5913 的 0.2.49 dry-run `c26fa5d3` 已通过，13:44:29 完成；无最终检查点、正式记录 0。文章 5559 的 `unknown` 检查点 5430 继续阻断。 | [本轮脱敏报告](acceptance/csdn-desktop-dry-run-0.2.49-20261030.md)及 SHA-256 已登记；按用户最新优先级暂缓首篇和重复测试。用户选择 5913 原样输出，但正文把团体标准称国家标准，且具体数值缺逐项出处；首次公开提交前仍须列明并取得确切记录的单次授权，不自动删稿。 |
| 简书 | 账号 302 登录失效；用户已将简书暂缓。 | 恢复原账号或确认新账号后再验收。 |

## 下一步与门禁

1. CSDN 0.2.49 技术 dry-run 及验收登记已完成，按用户最新优先级暂缓。当前集中百家号、今日头条、知乎：百家号需一次有界首拒诊断；头条先取得只读图片入口结构证据；知乎 0.2.50 固定枚举诊断包已归档，安装并取得新的限定窗口后再复测。知乎原账号重登与主体哈希绑定已完成，但 0.2.49 真实 dry-run 在提交前因标题或正文回读为空停止；已补固定状态诊断，须重新打包并取得新的限定窗口后才复测，不跳过预提交校验。头条账号 300／文章 5707 已在 0.2.47 的 49% 图片控件处再次停止，先离线定位真实图片入口，不继续盲试。
2. 首次真实发布仍须：新文章和可用账号、当前 12 小时内同账号/文章/内容配置 dry-run、脱敏验收和单记录灰度、确切记录单次授权。最终动作只一次；有检查点且收稿不明保持 `unknown`，不得重试。
3. 每个平台首篇成功后观察 24 小时、审计失败/未知/重复证据，并核对当前自动批准所需的公开 ID 和 URL 凭证。服务端与 sidecar 安全修复、平台自动路径及跨租户、撤销、24 小时边界测试已集成并部署；真 MySQL 测试已通过，实际新平台 canary 证据仍缺。由管理员单独批准或撤销桌面自动发布；线上发布门禁不变。放量后每任务本次执行仍须完整提交前检查。平台验收完成后基于最终源码重建 macOS 正常包和 Windows 内部包；正式签名和干净系统验收单独把关。

源码安全回归：最新服务端集成修复了头条假站测试在 Chrome 清理中卡住的问题；服务端 `go test ./... -count=1 -timeout=5m` **全量通过**，其中头条包约 146 秒；新平台白名单集成后的 `go test ./internal/domain/selfmedia ./internal/app/handlers -count=1` 通过；桌面 `go test ./... -count=1` 通过；sidecar `test_desktop_agents.py`、知乎、东方财富及新增自动路径集成重跑为 369 passed、1 个本机 Chrome 用例 deselected。当前代码的 `TestDesktopAutoApprovalMySQL` 与 `TestDesktopPublishStateMachineMySQL` 在一次性本机 MySQL 8.4 独立测试库真实通过，测试容器已停止移除，运行环境恢复 `idle`。0.2.44 验收包及正常包预打包门禁均 5/5，冻结 sidecar 与 Chrome 自检、DMG 和签名校验通过；`admin-web` 对新超管界面执行 `npm run build` 通过。本地只读 mock 的七平台页面与批准弹窗截图保存在 `/Users/mac/.codex/artifacts/desktop-auto-approval-ui-qa/`，视觉检查无截断或重叠，mock 服务已停止且未产生审批事件。边界审计此前在含本地伴随服务且 `contracts/` 同内容的主 checkout 通过。此工作树保留，不归档。
