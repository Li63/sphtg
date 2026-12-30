# 首篇桌面发布：并行开发契约

此文档是服务端、原生桌面端和 Python sidecar 三个独立 worktree 的共同接口。首篇目标是 macOS 内部联调；正式发布仍由用户在核对具体记录后单次授权。

## 设备签名接口

沿用现有 `/api/v1/desktop` 设备认证和签名，不向 Wails 前端暴露 Cookie、账号敏感配置或素材原始字节。

* `POST /dry-runs`：请求 `{account_id, article_id, declare_ai_generated}`。服务端校验设备、租户、账号权限、文章审核状态、平台规则与去重风险，按正式桌面任务相同的内容、账号配置和素材清单计算快照。响应 `{run_id, expires_at, snapshot_digest, task}`，其中 `task` 使用现有 `DesktopPublishTask` JSON 结构，但 `record_id=0`、`attempt_id=run_id`、`lease_id=""`、`checkpoint_challenge=""`。准备过程不创建 `publish_records`，不授予最终提交权限。run_id 为随机不可猜测 ID，准备结果 30 分钟内可执行。
  已创建的同账号同文章正式记录若仍是唯一一条、桌面 `pending` 且从未领取或进入最终提交，可刷新过期 dry-run 证据；准备和通过回报都复核该条件。任何已有尝试、租约、桌面事件或不确定收稿结果均拒绝刷新，正式记录 ID 不变。
* `GET /dry-runs/:id/assets/:assetId`：仅供创建该 run 的设备获取清单内素材；沿用正式桌面任务的 12 MiB 单文件、96 MiB 总量、类型及 SHA-256 校验。客户端负责下载到隔离目录并清理。
* `POST /dry-runs/:id/complete`：请求 `{status, platform_post_id, opened_editor, checkpoint_requested}`，`status` 只允许 `passed|failed|cancelled`。只有 `passed`、`platform_post_id="dry-run"`、`opened_editor=true`、`checkpoint_requested=false` 且 run 未过期、未重复完成时才持久化通过证据；重复提交相同结果幂等，冲突结果拒绝。服务端重新计算并核对文章、账号凭据和配置快照，变化则拒绝通过。响应只返回非敏感状态与证据时间。

三端共用既有 sidecar `publishStart` / `publishStatus` 协议；桌面端传 `dryRun=true`、空 `taskChallenge`、实际文章与素材。sidecar 在编辑器身份和结构基线通过后发出显式 `editor_ready` 事件；在 dry-run 下不得请求检查点或执行任何最终发布/确认点击，结果必须为 `platformPostId="dry-run"`。原有固定样稿模拟继续可用，但不能产生灰度通过证据。

## 持久化与门禁

服务端新增独立 dry-run 记录，保存 tenant/account/article/device、平台、客户端版本、快照摘要、状态及时间；不保存 Cookie、正文、代理或截图。只有该目标近 12 小时内通过、客户端版本不低于证据版本、当前快照相同的记录，才可通过桌面渠道灰度领取。文章、账号凭据或发布配置变化立即使证据失效。单条灰度还必须匹配已有 `canary_record_id` 与 `canary_account_id`。线上渠道继续使用原有线上 safe probe；桌面渠道不能被线上探针成败代替。既有跨渠道去重、账号互斥、平台故障熔断和最终检查点保持生效，不能用 dry-run 清除线上故障熔断。

平台验收状态 `accepted` 仍要求 HTTPS 证据 URL、SHA-256 和最低客户端版本。首篇流程先取得目标桌面 dry-run 证据并登记平台验收，随后创建新的指定桌面记录并配置单记录灰度；首篇成功及 24 小时观察结束前不扩大灰度。
更新同一平台的验收报告时，既有记录只要创建于连续有效的 `accepted` 时段内，仍可按最新报告、最低客户端版本和当前 dry-run 摘要接受领取；任何 `pending` 撤回或无效验收事件都会截断该时段，之前的记录不得跨越撤回后重新领取。

## 正式任务最终提交的人工门禁

正常 macOS 内部包对正式桌面任务调用 sidecar `publishStart` 时传 `humanControlMode="manual_final"`。此值是三端约定的独立模式；表单填写和常规页面校验照常执行，但填表结束后 sidecar 必须发出 `manual_submit_waiting` 事件，并以 `controlMode=manual_final_waiting` 停在等待人工最终按钮意图的状态；桌面 UI 同步显示记录、文章、账号。静默计时、倒计时、轮询、重启恢复或超时均不得自行请求 `checkpoint_request`、确认检查点或点击平台最终按钮。

人工最终按钮意图必须来自当前受信任的可见平台页面，且绑定当前目标控件。收到一次意图后仍要重新校验页面、账号、文章标题及内容指纹、素材和任务 challenge，再走既有云端一次性检查点及单次提交闩锁。检查点或结果不确定时保持 `unknown`，不得自动再次提交。桌面 UI 应显示当前记录、账号、文章和“等待人工最终提交授权”；主 Agent 可在验证门禁后手动开始批次以核查正式记录的领取和填表；用户未对该确切记录单独授权前，不得触发平台最终按钮。

## 集成及验收

主 Agent 独占本文件、状态卡及跨模块集成。服务端 Agent 独占迁移和服务端代码；桌面 Agent 独占 `desktop-login`；sidecar Agent 独占 `pybrowser`。各 Agent 在自己的 Codex 托管 worktree 编码和测试，提交后由主 Agent 按服务端、sidecar、桌面顺序集成。任何接口偏差先按本契约修正，不能各自扩展字段。

验收必须证明：旧账号/文章/客户端版本或过期证据无法领取，dry-run 无检查点及最终点击，线上门禁不变，未授权记录不能被桌面领取；正常 macOS 内部包只在用户点击“开始发布”后处理单条任务。真实最终提交不属于自动化测试。
