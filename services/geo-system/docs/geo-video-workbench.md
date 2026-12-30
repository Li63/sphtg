# GEO 与短视频工作台接入

## 部署顺序

1. 分别部署 GEO 中心服务、短视频工作台的数据库迁移与服务代码。GEO 使用 `0213_video_workbench_bridge`；工作台必须依次应用 `043_geo_bridge.sql`、`044_geo_billing_retry.sql`、`045_desktop_session_source.sql` 和 `046_geo_failed_billing.sql`。结算重试依赖 `044` 的 `next_attempt_at` 列，桌面会话来源隔离依赖 `045`，`046` 修复历史失败任务的计费状态。不要在 GEO 节点部署中启用本接入。
2. 在两端配置相同的高强度 `GEO_VIDEO_BRIDGE_SECRET`。GEO 设置 `GEO_VIDEO_WORKBENCH_URL` 为工作台服务根地址；工作台设置 `GEO_API_BASE_URL` 为 GEO 中心 API 根地址。服务间使用可信网络及 HTTPS。
3. 启动服务后，GEO 会扫描现有用户并同步直属企业账号；新增、改密、停用、角色变更和删除通过事务内事件继续同步。全量对账与事件投递分别运行，工作台暂时不可达时全量扫描不会阻塞增量事件重试；同一账号的投递串行执行。核对两端日志中的账号同步错误，并确认存量账号已到达工作台。
4. 在 GEO 平台端的「系统设置 / 计费」中将 `video_credits_per_second` 设为正整数。默认 0，此时 GEO 视频提交不可用。检查一笔测试任务的报价、成片时长、工作台结算状态、GEO 算力流水和企业余额。
5. 发布新版「一键发布」桌面客户端。旧版客户端没有 GEO 登录入口。

## 业务规则

- 仅 `org_admin`、`org_user` 且所属企业直属平台、未迁出节点、账号与企业均启用时可以登录。账号映射以 GEO 用户 ID 为主键，允许软删除后复用邮箱；登录只查询启用中的映射。工作台原账号仍使用原登录入口及业务路径。
- GEO 密码哈希仅在服务间同步；浏览器和桌面端只提交明文密码到工作台登录接口。工作台在 GEO 账号分支使用 bcrypt 验证，并在每次已登录请求向 GEO 核实当前账号状态和会话版本。桌面客户端的本地受保护接口及会话查询也会经工作台复核 GEO 身份。GEO 状态查询暂时不可用时工作台返回 503 并暂停 GEO 账号请求，桌面端保留本地会话供恢复后重试；GEO 确认账号失效时返回 401。
- 工作台账号来源由登录入口和会话记录明确区分。应用 `045` 时，来源无法可靠区分的历史 `geo:` 前缀桌面刷新会话会失效，受影响用户需重新登录。
- 每次任务提交只要求 GEO 企业算力余额大于 0，并固化当前每秒价格。任务失败不扣费。任务完成后按最终 MP4 时长向上取整到秒，使用任务固化的单价结算。该项消费允许余额变成负数；余额回正前不可提交新任务。
- 工作台将待结算记录与完成任务放在同一事务，并用企业级账务门禁串行化「新任务提交」和「成片转待结算」。按任务唯一标识向 GEO 重试结算。待结算期间成片可领取，但同企业的新视频提交被拒绝。GEO 结算单与算力流水在同一事务，重复请求不会双扣。

## 运维核对

- GEO：检查 `video_workbench_account_events` 的 `delivered_at IS NULL`、`attempts`、`next_attempt_at` 和 `last_error`；失败事件按 30 秒起步、最多 15 分钟的退避时间重试，不会一直占住队首。监控错误级日志事件 `video account sync repeatedly failed`（连续 3 次失败）、`video account reconciliation incomplete`、`video account outbox query failed`、`video account sync failure record failed` 和 `video account sync delivery record failed`，作为同步失败告警；故障恢复后确认待发送事件数归零。另检查 `video_workbench_quotes` 的 `status`、`charged_seconds`、`charged_credits`。
- 工作台：检查 `geo_accounts` 的账号状态；`geo_video_billing` 中 `status='pending'`、`attempts`、`last_error`，最终失败任务应为 `status='failed'` 且不进入结算队列。`geo_tenant_billing_gate` 用于串行化同企业任务提交与成片结算，不记录余额。排除网络或鉴权故障后，后台任务会按原结算键重试。
- 上线前必须保持三端数据库备份，并按“迁移 → 服务 → 账号核对 → 配价 → 客户端发布”的顺序开启 GEO 用户使用。
