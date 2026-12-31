# 短视频矩阵与实景直播 · 联合验收记录

2026-12-30　｜　[打开 44 项按钮与规则评审](../outputs/01a2c0ef-7421-7b12-97c8-84324a3839db/来客营销伴侣_双AI按钮验收.html)　｜　[对照四端按钮表](../outputs/01a2c0ef-7421-7b12-97c8-84324a3839db/来客营销伴侣_按钮功能速查.html)

Gemini 4 Neon 依据两个通用业务场景提出 6 组验收用例。Codex 在本机用 Ego 检查商家端，在隔离的演示数据上测试后端，并静态对照安卓端。以下是本次工作区副本的结果。只做产品核对和验收，未改业务源码，未把本地源码、文档或控件表交给外部模型。

## 本轮最先处理的两件事

1. 让手机真正读到配置好的语音组。演示店铺的实测返回中有 2 条讲解、1 条商品语音，安卓当前读取的根层列表没有任何音频。
2. 让每条插播答复都有结束回执。服务端按任务号推进播放。首条答复没有结束回执，第二条就会留在等待队列。网页回复演练成功无法证明手机已播出。

## 复现、责任范围与验收条件

优先级为本轮建议。P0 表示影响开播与紧急停止，P1 表示影响正常业务操作。以下项目未标记为已修复。

| 优先级与功能 | 操作及本次证据 | 修复后如何验收 | 主要位置 |
|---|---|---|---|
| P0 · M03-14 拉取语音包 | 现场配对后读取场景。接口有 `script_groups[].clips` 及 `products[].audio_group.clips`，安卓仅读 `data.clips`。 | 普通话术能按组播放，商品讲解能按商品取用。无可播内容时显示原因，不能仅报就绪。 | 安卓 LaikeLiveClient.fetchBundle ↔ 服务端 live_device.bundle |
| P0 · M03-18 连续提问 | 第一条回答地址，第二条回答量窗。回报空缺或错误编号时，实测仍有 1 条等待。安卓未见发出 `PLAYBACK_STATE`。 | 上报正在讲解的片段，首条答复结束时用其 `task_id` 作 `current_clip_id`。确认 A → B → 恢复原讲解，无重叠。错误、跳过和去重也要能释放队列。 | 安卓 LaikeLiveClient、MainActivity 与 VoiceBroadcastController ↔ live_device.Player.state |
| P0 · M03-14 停止播报 | 停止只清本地队列，评论回调仍可发送。新回复在判断是否运行之前入队。 | 播放中停止，注入迟到答复再重新开播。旧问题不出声，服务端也收到停止状态。 | MainActivity、VoiceBroadcastController.stop / enqueueReply |
| P1 · M03-16 组间隔 | 场景包有 `group_interval_sec`，控制器配置未接收该值。 | 两组各两句。0 秒时连续，3 秒时只在组与组之间暂停。 | MainActivity、VoiceBroadcastController.configureScene |
| P1 · M03-14 跳过当前句 | 手动跳过与被答复打断都走未完成分支，顺序模式回退游标。 | A 播放时点跳过，应播 B。再用答复打断 A，按约定恢复，不能把两种行为混用。 | AndroidMediaPlayerAdapter.stopCurrent、VoiceBroadcastController.playNext |
| P1 · M03-18 插播时机 | 网页可选自然换气，安卓与立即打断共用停止逻辑。 | 同一条长句在句中收到提问，分别听立即打断、自然停顿、句末播出。 | VoiceBroadcastController.enqueueReply |
| P1 · M02-09 历史改稿 | Ego 先生成图片，再重新登录，从默认视频页点历史图片，模型与清晰度均无选中值。直接发送报规格不支持。 | 恢复可用参数和参考图，失效的规格明确提示。有效配置重新计价并可发送。 | MatrixView.selectConversation |
| P1 · M02-04 多选账号 | Ego 只看到选择账号组，表单固定 `account_select_mode=group`。 | 支持按组或选账号，选 3 个账号中的 2 个，预览不出现未选择的账号。 | MatrixView.planForm ↔ matrix_publish.Selection |
| P1 · M02-05 指定星期 | 切换后没有具体星期控件，表单未提交 `weekdays`。 | 选择周三、周五，预览和保存结果只含这两天。 | MatrixView ↔ matrix_schedule.schedule |
| P1 · M02-05 一次性定时 | 切换后没有具体日期，缺 `run_at`。 | 选未来北京时间，展示只执行一次的安排，拒绝已过去的时刻。 | MatrixView ↔ matrix_schedule.schedule |
| P1 · M02-06 发布记录 | 记录页有刷新和状态，未见按批次、账号搜索及单条详情入口。 | 可定位待核对的一个账号，核实平台是否收到作品，防止成功账号重复发布。 | MatrixView ↔ matrix_publish.records |

另有一处预览显示限制。测试版 MatrixView 只展示前 12 条匹配项，18 条计划最后 6 条无法逐一核对。修改选择后，原有预览也应失效。该项已写入按钮表“预览安排”的观察栏。

## 本机验证记录

- 前端通过 Vue 类型检查和 Vite 构建。用 Ego 操作隔离商家账号。视频取前 4 秒，海报保留 2.5 秒，成片实测为 6.52 秒、720 × 1280、H.264 与 AAC，源文件仍在。生成内容使用演示服务，混剪调用真实 FFmpeg。
- 初跑缺少 FFmpeg 和 FFprobe，24 项通过、4 项失败。临时加入项目自带的 FFmpeg 可执行文件及 FFprobe 5.1.0 后，以下 3 份测试共 28 项通过。此结果要求运行时能找到两个程序。未修改系统 PATH 或项目依赖。
- 两项独立检查分别统计本地场景包内的音频分布，以及模拟缺少回执、错误回执、正确回执和停止后的队列。检查通过表示复现了服务端行为，安卓缺口仍存在。
- 旧版 PC 直播另有 5 项依赖 LiveKit 的测试因环境缺包跳过，不计入以上 28 项。真实平台授权、发帖、外部模型、实际扣费、手机收音及端到端延迟未测。

在已有测试依赖且可执行 ffmpeg 和 ffprobe 的环境中，从项目根目录运行核心测试。

```powershell
Set-Location apps/api-server
.\.venv\Scripts\python.exe -m pytest tests/test_matrix.py tests/test_matrix_engine.py tests/test_live_p0.py -q
```

## 源码定位

- [矩阵表单与历史对话](../apps/web-portal/src/views/merchant/MatrixView.vue) · [评论演练与场景管理](../apps/web-portal/src/views/merchant/LiveStudioView.vue)
- [排期与轮排](../apps/api-server/app/matrix_schedule.py) · [发布与账号校验](../apps/api-server/app/matrix_publish.py) · [语音包与队列](../apps/api-server/app/live_device.py)
- [安卓联网与事件](../apps/android-live-helper/app/src/main/java/com/laike/livehelper/network/LaikeLiveClient.kt) · [安卓播放控制](../apps/android-live-helper/app/src/main/java/com/laike/livehelper/engine/VoiceBroadcastController.kt) · [安卓操作入口](../apps/android-live-helper/app/src/main/java/com/laike/livehelper/MainActivity.kt)

## 仍需产品确认

批量生成三条差异化视频、单个账号过期时是否跳过继续发、是否另设一秒内静音的紧急接管键，均属于 Gemini 提出的扩展验收设想。现有的单条多素材混剪、多平台多账号运营和手机实时问答保持原有业务目标。已有 GEO 系统继续复用。
