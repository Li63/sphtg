# 桌面五平台放量契约

基线：`9cc5d20c`。首篇搜狐记录 5963 已对账成功，不得再次提交同一文章、账号和平台组合。本契约补充[首篇桌面发布契约](desktop-first-publish-contract.md)；未提到的设备签名、素材限额、事件序列、租约和一次性检查点沿用原约定。

## 任务与提交模式

服务端 `DesktopPublishTask` 增加 `final_submit_mode`，值为 `manual_final` 或 `auto_final`。claim 时由服务端决定并写入 `DesktopPublishLease`，模式计入任务快照摘要；桌面不能自行升级模式。缺失、未知模式和低于自动模式最低版本的客户端均不得自动点击。`manual_final` 保持现有 `manual_submit_waiting`、人工按钮意图和 `submit_initiator=human`；`auto_final` 由桌面映射到 sidecar 的 `humanControlMode=parallel`，使用已有静默窗口、倒计时、用户介入取消、单次提交闩锁和持久化预提交检查点，检查点 `submit_initiator=agent`。

服务端在最终检查点的事务中重查租约模式、当前批准状态、版本、桌面渠道门禁、平台故障熔断、账号、记录和去重证据。批准撤销或条件变化后，尚未完成检查点的任务停止；已经有检查点或结果未知的任务保持 `unknown`，不得重新领取或自动重试。手动“开始发布”始终是批次唯一启动入口。

sidecar `publishStatus` 可选透传脱敏 `submissionReceipt` 枚举，桌面在完成请求中以 `submission_receipt` 上报；服务端持久化为审计证据。此枚举不能单独使桌面记录转为 `success`，仍须平台文章 ID/链接或可信人工核对；旧客户端缺失字段时保持兼容。

## 平台级自动放行

管理端新增 `GET /selfmedia/desktop-auto-approval`、`GET /selfmedia/desktop-auto-approval/:code/history`、`PUT /selfmedia/desktop-auto-approval/:code` 和 `POST /selfmedia/desktop-auto-approval/:code/confirm-canary`。写入批准请求包含 `status=approved|revoked`、`minimum_executor_revision`、`evidence_url`、`evidence_sha256`、`reason`；操作者来自认证会话。批准与撤销追加事件，不覆盖历史。批准必须有该平台单记录桌面真实收稿成功、完整 24 小时观察、无未解决的重复或未知结果、HTTPS 脱敏验收报告及 SHA-256；平台失败或撤销立即阻断新自动提交。

`confirm-canary` 只用于修复已人工核对收稿、但先前因 `unknown` 留在 `failed` 的灰度状态：在同一事务核对当前指定 canary 的账号、记录、平台、人工审计事件与平台文章 ID/链接，幂等写入 `observing`，观察起点取人工核对时间，不取原未知时间。无可信收稿凭证不得修复，操作写入独立追加式管理员审计。人工对账不会隐式覆盖 `failed`，必须显式调用此接口。

批准范围为该平台的所有租户和账号，**只作用于桌面渠道**；线上渠道仍按原有线上探针和门禁执行。首篇 canary 必须匹配目标账号、文章、内容及配置摘要、合格版本和近 12 小时桌面 dry-run；平台自动放量后，每条任务在本次浏览器执行中完成身份、内容和素材预提交检查，不要求另做事前逐文章 dry-run。无效账号、熔断、去重冲突或检查失败均不得请求最终检查点。

## 集成与验收

服务端 Agent 独占 `server/` 和迁移，sidecar Agent 独占 `pybrowser/`，桌面 Agent 独占 `desktop-login/`；主 Agent 独占契约、状态卡、集成、打包与真实联调。分别在独立托管 worktree 开发，按服务端、sidecar、桌面顺序集成。测试必须覆盖旧客户端、模式伪造、批准撤销、24 小时边界、渠道隔离、跨租户平台放行、账号错配、重复记录、租约恢复、人工打断和 `unknown` 不重试。

当前有限联调优先级按用户最新选择调整为今日头条（含“头条号”）、知乎、百家号、东方财富；搜狐已完成首篇闭环，CSDN 已有通过的桌面 dry-run 和验收事件，简书暂缓。今日头条优先核对固定作者身份，知乎、百家号、东方财富分别完成新文章的真实后台 dry-run、指定记录人工单次提交和平台收稿对账；任一平台受阻时记录阶段及证据并推进下一平台，不放宽账号或内容校验。当前候选为今日头条 5707、知乎 3295、百家号 5567、东方财富 3931；东方财富原候选 3298 因另一平台同文 `unknown` 被租户全部去重拦截，5760 因正文图片无法逐张核验在浏览器填写前停止。候选仅用于填表验证，首次公开提交须重新核对文章原文、账号、重复证据及确切记录，并单独获得授权。平台批准自动发布后，手动启动的批次按服务端签发模式执行。macOS 内部包先验收，随后经 SSH wind 构建 Windows 内部包；正式签名及干净系统验收是后续发布门禁。
