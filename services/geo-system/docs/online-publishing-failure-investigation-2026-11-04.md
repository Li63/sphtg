# 线上发文失败调查与待审补丁（2026-11-04）

## 固定批次与补充快照

- **原批次 58 条**：北京时间 2026-11-04 14:20 截止，`created_at` 在 11-02 至截止时刻、监测快照为 `failed` 的非验收线上记录。11-02 有 18 条，11-03 有 22 条，11-04 有 18 条。提交前 48 条；有最终提交检查点 10 条。版本指纹 `current` 3、`other_recorded` 55。以下平台表只统计这 58 条。
- **15:03 补充快照新观察到 4 条**：单独列在下表之后，不回填原批次。合计观察到 62 条：提交前 50、有检查点 12；`current` 6、`other_recorded` 56。这里的“新”表示在第二次监测快照中新增，不推断其精确创建时刻。
- 逐条只读复核台账存于本机受限状态目录，不纳入仓库。记录级详情、稿件标题、账号身份、原始异常及完整 URL 不进入本报告。
- 证据等级评价诊断字段的定位能力，**不代表平台收稿结论**。原批次：检查点且收稿未知 10、阶段诊断 47、仅记录级 1；补充快照增加检查点 2、阶段诊断 2。
- 线上 Go/Python 进程内容分别与现存对应可执行文件一致；`manifest_state=commit_mismatch`，发布清单声明的三个文件摘要均与现存文件不符。只能按记录的执行器指纹分 `current`/`other_recorded`，不能把某个源码提交或归档认作每条记录运行时的确切代码。

| 平台 | 原批次（提交前 / 检查点） | 直接失败点与证据 | 版本 `current` / `other_recorded` | 判断 |
| --- | ---: | --- | ---: | --- |
| 知乎 | 19（19 / 0） | `format_repair_exhausted/body_write` 19；尝试到 `clear/PlatformDownError` | 2 / 17 | 原诊断无法区分空白探测和旧稿清空校验；具体根因未证实 |
| 简书 | 9（9 / 0） | `platform_down/new_note_nonempty` 6；`platform_down/editor_prepare` 3 | 0 / 9 | 6 条触发新笔记非空保护；回执、路由、编辑器细因尚不明 |
| 头条 | 11（10 / 1） | 提交前：`platform_down/body_write` 6、`editor_prepare` 2、`image_toolbar_missing` 1、`unknown/body_write` 1 | 1 / 10 | 6 条正文尝试已到 `html_only_paste/complete`，旧阶段名不足以证明后续失败仍在正文；1 条检查点收稿未知 |
| 百家号 | 12（6 / 6） | 提交前：`editor_load_timeout` 3、`editor_navigation` 1、`unknown/body_editor` 1、`platform_down/-` 1 | 0 / 12 | 只定位到加载或编辑器阶段；6 条检查点收稿未知 |
| 网易号 | 2（2 / 0） | `platform_down/body_editor` 2 | 0 / 2 | 编辑器解析细因未知 |
| 搜狐号 | 1（1 / 0） | `platform_down/public_home` 1 | 0 / 1 | 导航落到公开首页；触发原因未知 |
| 一点资讯 | 1（1 / 0） | `format_repair_exhausted/body_write` 1；官方模型尝试到 `write/OtherError` | 0 / 1 | 写入未确认，具体原因未知 |
| 哔哩哔哩 | 1（0 / 1） | 最终提交检查点 | 0 / 1 | 收稿未知 |
| CSDN | 1（0 / 1） | 最终提交检查点 | 0 / 1 | 收稿未知 |
| 什么值得买 | 1（0 / 1） | 最终提交检查点 | 0 / 1 | 收稿未知 |

补充快照的 4 条，与上表隔离统计：

| 平台 | 条数 | 版本 | 失败点与重试证据 | 当前结论 |
| --- | ---: | --- | --- | --- |
| 百家号 | 2 | `current` 1、`other_recorded` 1 | 最终提交检查点、人工失败标记；`verification=waiting_for_adapter` | 收稿未知，不能重排 |
| 头条 | 1 | `current` 1 | `unknown/body_write`，无检查点；尝试 `html_only_paste/complete`，`retry_safety=outcome_unknown` | 不能由正文尝试完成推断最终收稿，也不能重试 |
| 网易号 | 1 | `current` 1 | `platform_down/body_editor`，无检查点；`retry_safety=safe_before_submit` | 属于提交前失败；本次未操作该记录 |

12 条带检查点的记录均有人工失败标记、`verification=waiting_for_adapter`。现有 `READ_ONLY_UNKNOWN_VERIFIERS` 为空，没有能证明当前账号、平台时间、标题、唯一匹配和完整分页的管理列表适配器。`failed` 人工标记不能证明平台未收稿；这 12 条继续视为 `unknown`，不改旧记录状态、不再次提交。

## 提交后只读核验可行性复核

对 15:03 快照中的 12 条检查点记录做了只读结构核对：百家号 8、头条 1、哔哩哔哩 1、CSDN 1、什么值得买 1。12 条都保留了提交标题和检查点摘要，且都没有稳定的平台账号身份哈希。缺失的身份哈希不能用账号显示名代替；若走旧记录的推断路径，必须另外证明当前会话确属目标账号，并穷尽覆盖提交时间窗的管理列表，才可能判断唯一匹配。

进一步只读核对这 12 条关联的 10 个平台账号：账号表的 `platform_subject_hash` 均为空，`login_name` 均为空，`extra_config` 没有可用的平台 UID 字段；12 条对应的加密登录态均非空、账号状态均为 `healthy`，但这两项不能证明 cookies 当前有效或与页面账号一致。关联的既有桌面登录会话也没有非空的 `platform_subject_hash`。本轮未解密、导出或展示 cookies；显示名和可能存在于 cookie 内的值均未被当作稳定 UID 证据。

代码层面，Go 的 `pyBrowserUnknownReadOnlyPlatforms` 和 Python 的 `READ_ONLY_UNKNOWN_VERIFIERS` 当前均为空。请求会在获取浏览器会话前返回 `unsupported`，因此现行 `verify_unknown` **不会**为目标账号加载 cookies，也不会读取账号身份、标题、平台时间或分页。它预留的隔离流程可以在平台适配器经过验收后获取临时会话、注入账号 cookies 并关闭页面；现有实现不能据此断言这 10 个账号的 cookies 可用，也不能生成完整列表凭证。离线用例验证了无适配器时不获取浏览器，以及有测试适配器时隔离会话和敏感字段清理。没有为填补证据缺口注册或实现猜测性适配器。

| 平台 | 当前只读页面证据 | 未满足的核验条件 |
| --- | --- | --- |
| 头条 | 一个已登录会话显示账号、作品标题、平台时间、292 条内容和分页 | 会话账号与目标检查点记录的账号不一致；因此未用该列表搜索标题或推断收稿，目标记录仍为 `unknown` |
| 哔哩哔哩 | 图文管理页已登录，页面显示 0 条 | 未证明该会话与目标记录账号相同；“0 条”不能证明未收稿 |
| CSDN | 管理页要求登录 | 无当前账号身份和管理列表 |
| 百家号 | 管理页要求登录 | 无当前账号身份和管理列表；8 条均不能凭人工失败标记重发 |
| 什么值得买 | 本轮无可核验的目标账号管理列表 | 无账号、平台时间和完整分页证据 |

没有平台满足账号绑定、标题、平台时间、唯一匹配及完整分页的整条证据链；不新增只读适配器，不修改这 12 条的状态或提交动作。

### 15:38 新观察批次（与前述 62 条隔离）

监测快照时间为北京时间 2026-11-04 15:38:56，`healthy=true`、`gate_healthy=true`、`manifest_state=commit_mismatch`。新增一条 `failed` 和一条 `unknown`，两条的 `executor_revision` 均存在并匹配当时运行文件指纹；`current` 不证明发布归档与清单一致。

| 平台 | 快照状态 | 只读定位 | 平台收稿判断 |
| --- | --- | --- | --- |
| 知乎 1 条 | `failed`，15:29 创建 | 无最终提交检查点；`format_repair_exhausted/body_write`；`clipboard_html` 尝试止于 `clear/PlatformDownError`，没有更细的失败子阶段；`retry_safety=safe_before_submit` | 提交前失败；本轮未重试 |
| 百家号 1 条 | `unknown`，15:25 创建 | 有最终提交检查点；`submit_result_unknown`、`verification=waiting_for_adapter`，无自动核验适配器 | 平台收稿未知，不能重试 |

百家号这条记录在快照之后于 15:39:15 被人工标为 `success`。随后只读查询确认：没有平台文章 ID、已发布 URL、发布时间或提交回执；核验仍为 `waiting_for_adapter`，人工审核结果是 `success`。因此**数据库状态已变，但平台收稿仍未证实**。这暴露出在线检查点记录可以在缺少平台凭证时被人工标为成功的复核风险，需单独审阅；本轮没有代替平台作成功或失败判断，也没有操作该记录。

15:41:37 的下一次授权监测输出为 `new_failed=0`、`new_result={failed:0,unknown:0,success:0}`、`new_manual_success=1`、`new_automatic_success=0`、`status_changes=2`，健康与 19 项门禁仍正常，清单仍为 `commit_mismatch`。监测脚本的 `status_changes` 计数还包括错误码、阶段、核验阶段和人工/自动标记变化，不能把 2 直接解释为两条状态转移。按该时段的只读更新时间核对，两条相关记录分别是：

- 上述百家号记录的人工 `success`：追加事件为 `success` 且记录了最终提交证据；记录本身没有平台回执。这解释了 `new_manual_success=1`，绝非平台自动成功。
- 另一条东方财富记录现为 `unknown/submit_result_unknown`：有最终提交检查点、执行器指纹、`publish_control` 阶段，`verification=waiting_for_adapter`；没有平台文章 ID、已发布 URL 或发布时间，也没有人工确认。监测只保存最新水位，本轮无法从持久水位重建它在上一采样时的确切状态或字段差异；平台注册结果继续未知。

这两条记录均未进行平台列表的合格只读核验。本轮没有重试、改状态或提交。

### 16:18 人工确认复核（15:03 固定批次之后，与前述统计隔离）

最新授权监测输出 `new_manual_success=2`、`status_changes=2`、`new_failed=0`、`new_automatic_success=0`，`manifest_state=commit_mismatch`。只读监测水位定位到头条和东方财富各一条 `current` 记录，均在 15:03 固定批次之后创建，保留最终提交检查点，现为人工标记的 `success`，`verification=waiting_for_adapter`、`auto=false`。`current` 只说明执行器指纹匹配当时运行文件，不证明发布清单与归档一致。

| 平台 | 当前人工确认 | 平台凭证只读核对 | 收稿结论 |
| --- | --- | --- | --- |
| 头条 1 条 | `manual=true`，有最终提交检查点 | 记录没有平台文章 ID、已发布 URL 或发布时间；没有 `post_submit_navigation` 目的页回执；没有合格的目标账号管理列表核验 | 平台收稿未证实 |
| 东方财富 1 条 | `manual=true`，有最终提交检查点；先前为 `unknown/submit_result_unknown` | 记录没有平台文章 ID、已发布 URL 或发布时间；没有 `post_submit_navigation` 目的页回执；没有合格的目标账号管理列表核验 | 平台收稿未证实 |

两条记录的 `manual_review_evidence` 中也没有平台文章 ID、URL 或平台发布时间。现行只读未知结果适配器注册表为空，`waiting_for_adapter` 未提供账号身份、标题、平台时间、唯一匹配和完整分页的管理列表证据。因此本次只记录**人工确认 2 条、自动成功 0 条**；数据库 `success` 不等于已证实平台注册成功。没有改记录、重试、发文或部署。

## 待审代码变更

待审分支已在独占 worktree 重放到 `master` 的 `900b98cd` 基线，尚未合入主 checkout。处理重叠改动时，头条继续保留主线 `desktop_execution` 的可信标题及正文输入分支，并在正文完成后更新线上诊断阶段；简书测试同时保留主线桌面安全夹具和本次诊断用例。其他重叠文件由 Git 自动合并后纳入下述离线回归，不用旧执行器指纹推断新基线的生产效果。

1. **重试闸门**：线上记录只要有最终提交证据，就拒绝人工选“失败”；旧版已经人工标失败的此类记录也拒绝手动重发。保留普通 `safe_before_submit` 提交前重试路径。该保护不修改桌面人工审核规则。
2. **失败位置**：知乎把空白探测、选取、删除、清空校验拆成四个固定子阶段；简书把新笔记回执、路由、编辑器、初始身份分开，同时保留精确命中的 `new_note_nonempty`；百家号把空白根节点、重新导航、标题缺失、路由未确认分开，保持既有两次重新加载上限；网易号把页内、iframe、编辑器缺失、写前能力和清空失败分开。上述字段只记录固定枚举，不改变写入、回退、重试或最终提交动作。
3. **网易号 frame 计数**：编辑器解析时仅读取 `page.frames` 数量，扣除主 frame 后存 `0`、`1`、`2_plus` 或 `unobserved`；写前 Draft 原子图片能力检查失败时重新观察同一计数。无 frame URL、正文、账号或稿件身份。Python schema、Go DTO/验证/存储和监测探针统一校验；监测只输出失败记录在四个桶中的有界计数。编辑器解析失败和写前检查失败的离线用例均证明停在正文写入前。
4. **一点资讯**：清空目标缺失记 `yidian_editor_missing`，清空执行结果无法确认记 `yidian_clear_unconfirmed`，官方 `setContent` API 缺失记 `yidian_official_model_unavailable`，写入返回异常、未知值或无法确认记 `yidian_write_unconfirmed`；初始编辑器解析失败仍记 `yidian_editor_unresolved`。对应内部 JS 只返回固定状态，Python 只接收这些状态。既有正文写入协议在尝试写入后返回失败时停止：当官方模型返回“不可用”时，尝试记录仅有 `official_model/write/OtherError`，`insert_html` 与 `dom_range` 不会启动。因此“模型不可用后备用路径失败或成功”不是现有协议可达的组合态。若官方路径仅在清空前失败，备用路径可按既有协议继续；备用写入失败标终局 `yidian_write_unconfirmed`，备用写入成功则清除先前的失败子阶段，早期失败仍在有界尝试中。旧一点资讯记录只有 `write/OtherError`，不能由新标签追溯为模型缺失或编辑器失效。
5. **头条阶段与观察**：在导航、标题、封面、正文、正文后字段和最终表单间更新阶段，避免正文写入完成后仍滞留在 `body_write`。写入派发、DOM 回读、图片回读、封面复核及表单正文校验各有固定失败子阶段。正文回读后只读一次可见字数提示，只保存 `aligned`、`low`、`unobserved`；不保存字数、不以该观察放行或阻止提交。
6. **搜狐号及检查点平台**：已有公开首页分类及账号身份门禁，离线用例确认会停在提交前。当前 Chrome 会话只读访问源码中的私有内容管理入口，最终落到显示登录/注册的 `public_home`；这仅复现拦截类别，不能证明原失败记录当时的登录态或入口变化。本次不更换入口、不放松身份门禁。哔哩哔哩、CSDN、什么值得买的检查点没有足够收稿凭证，本次不改平台发布动作。
7. **诊断契约和探针**：固定枚举、头条 `word_sync_state` 与网易号 `frame_count_bucket` 贯穿 Python schema、Go DTO/验证/存储和监测探针；探针用 `HEX(extra)` 无损读取 MySQL JSON，识别 `manual_review_failed`。初次只读探针返回 728 条记录、19 项门禁、Go/Python 各一个健康进程及 `commit_mismatch`；未由本调查运行会写监测水位的入口。

复核其余平台计划项：知乎、简书、头条、百家号的固定诊断和原有停止边界均有离线覆盖；搜狐号公开首页门禁、哔哩哔哩/CSDN/什么值得买检查点保持不自动重发。未发现另一个有证据支持的同类字段缺口。

原 58 条和新增 4 条不能靠新诊断字段追溯细因。下一次只能观察自然产生、执行器指纹明确属于新版本的失败，按相同固定子阶段比较；无新样本的平台标“未验证”。不能为取得样本新建发布任务或对未知结果重发。

## 离线验证与限制

- 在 `master` `900b98cd` 基线上，Go 相关包 `go test ./internal/domain/selfmedia ./internal/infra/pybrowser ./internal/app/handlers` 通过。SQL mock 核验有检查点的线上人工失败在事件写入前被拒、旧人工失败不能重排；`safe_before_submit` 普通重试的更新参数包含 `status=pending`、`final_submit_started_at=NULL`，且限定原状态 `failed`。MySQL 集成用例因未提供 `GEO_TEST_MYSQL_DSN` 跳过。
- Python 合跑线上诊断、平台发布、检查点、`verify_unknown` 以及主线桌面原生输入和安全门相关用例：828 通过、5 跳过。监测探针单元测试 7 通过。没有使用目标账号的真实 cookies 发起平台请求。
- 全量 `go test ./...` 曾在无关浏览器探测包长时间运行后终止，不能计为通过。Ruff `E402` 检查通过；全量 Ruff 检查受旧代码中的未定义变量和未使用导入阻塞。
- `contracts/audit_boundaries.py` 在该 worktree 中缺少被仓库忽略的本地伴随服务，未得到有效审计结果。未运行 Docker、未发布、未切换生产、未改 19 项门禁和线上旧记录。

## 经批准后的集成、切换与回滚

1. 按单一集成顺序审阅并合入补丁；由当前运行栈所有者持有运行锁，从干净集成提交执行 `scripts/dev-runtime.sh exclusive -- geo_system/scripts/release-mac.sh --full --skip-frontend`。核对包、清单与三个实际文件的 SHA-256，确认没有意外前端内嵌资源变化。
2. 切换前只读记录进程数、健康、版本、文件摘要、19 项门禁和在途状态。备份并校验旧 Go 可执行文件、Python 文件及目录、Python 归档与发布清单。用现有受控停启和失败回滚流程一次性切换经核验文件，不新建发布任务。
3. 切换后核对健康、单进程、实际进程文件摘要、版本和清单；仅监测自然产生的新指纹记录。若任一不符，由同一运行所有者恢复整组备份，再核对健康、门禁与记录状态。无数据库迁移；`unknown` 记录保持原状。

补丁集成和生产切换仍待用户明确批准。
