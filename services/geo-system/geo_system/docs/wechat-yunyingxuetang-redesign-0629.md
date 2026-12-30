# 微信公众号 ×「运营学堂」重构设计（0629）

> 目标：把"微信公众号"从当前"企业自有获客号"的语义，重构为
> **中心/代理（两种）配置 → 下发给企业客户 → 在企业客户侧体现为「运营学堂」** 的统一能力。
> 企业客户关注其**上级（代理或中心）的公众号**、绑定本企业，从而接收各类业务通知与运营知识/资讯。
> 企业自己的 AI 官网不需要公众号功能。

---

## 1. 背景与语义反转

### 1.1 用户诉求（拍板）
1. 企业客户去关注**我们的代理（两种）/中心**的微信公众号，以接收各类信息。
2. 「运营学堂（商学院）」= 代理（两种）或中心给到企业客户的各类信息和知识。
3. 公众号原理：让企业客户在公众号上**绑定信息**，然后我们可以发送 **通知 / 知识 / 信息**。
4. 企业客户自己的**企业 AI 官网，不需要**这个功能。
5. 公众号是**中心/代理设置好之后提供给企业客户**的功能，在客户侧统一体现为「运营学堂」。
6. 推送内容要尽量完整，至少覆盖：文章发布成功、媒体发布状态、自动任务相关、AI 测评相关；
   并要有**自定义菜单**、**自定义自动回复**等。

### 1.2 现状与诉求的根本错配（本次重构的命门）
当前 `wechat_official_accounts` 有三种 `owner_type`：

| owner_type | 含义 | 解析函数 | 关注者 |
|---|---|---|---|
| `platform`（中心） | 商学院/品牌推送号 | `ResolveForTenant`（向上找） | 直属中心企业的运营者 |
| `agent`（代理） | 商学院/品牌推送号（白标隔离，不回落平台） | `ResolveForTenant` | 该代理旗下企业运营者 |
| `tenant`（企业自有号） | 企业自己的"获客号"，收 C 端客资 | `ResolveTenantOwnAccount` | 企业的 C 端客户 |

**错配点**：所有"主动推送（报告/批量/告警）+ 运营关注二维码 + 自定义菜单 + 自动回复 + 推送开关"
目前**全部锚定在 `ResolveTenantOwnAccount`（企业自有号）上**——也就是企业自己的公众号。
而新诉求是这些能力都应落在**上级（代理/中心）号**上（`ResolveForTenant`），并由代理/中心配置。

> 结论：本次不是"加功能"，而是**把挂载点从"企业自有号"整体调转到"上级代理/中心号"，并废弃企业自有号这一层**；
> 同时**扩展推送事件目录**、把**菜单/自动回复配置权从 portal 迁到 admin/agent**、把 portal 侧整合为「运营学堂」消费 + 绑定入口。

---

## 2. 核心概念模型（重构后）

### 2.1 角色与归属
- **中心（platform）**：总后台 admin-web。直属中心的企业归它。
- **两种代理**（本质是同一 `org_type='agent'` 的**两种运营形态**，非两种组织类型）：
  - **中心代理**：`org_type='agent', parent_agent_id=0`，在中心 agent-web 运营。
  - **节点代理**：同一代理通过 license 在**独立部署的 node** 上白标运营；node 启动时从中心学得
    `AgentTenantID`，本地新建企业自动锚定 `parent_agent_id = nodeAgentID`。
  - 两种形态的"应关注号"解析口径**完全一致**（都走 `ResolveForTenant`），区别只在**部署位置**：
    节点有自己的 DB 和自己的 `wechat_official_accounts`，节点上配置的就是该代理在节点上的号。
    → **无需为节点写特殊逻辑**，沿用现有联邦地基即可。
- **企业客户（enterprise tenant）**：`org_type='enterprise'`，`parent_agent_id` 决定归属
  （>0 归该代理；=0 直属中心）。

### 2.2 「应关注号」解析（已存在，复用）
`wechatmp/service.go:ResolveForTenant(tenantID)`（**白标命门，保留不动**）：
```
agentID := resolveOwnerAgent(tenantID)         // agent→自身; 有 parent_agent_id→父代理; 否则 0
if agentID > 0:  返回 owner_type='agent' & agent_tenant_id=agentID 且 enabled=1 的号
                 未配/禁用 → 返回 nil（绝不回落平台号，防白标泄漏）
else:            返回 owner_type='platform' 且 enabled=1 的号
```
> 这正是"企业客户应关注谁的号"的权威解析。重构后**所有面向企业客户的能力都走它**。

### 2.3 关注 + 绑定流程（重构后）
```
企业客户(portal)进入「运营学堂」
   → 页面展示「关注[代理/中心品牌]公众号」带参二维码（账号=ResolveForTenant，scene=bind_<tenantID>）
   → 企业运营者用微信扫码并关注
   → 微信回调 subscribe/SCAN 事件到该代理/中心号的回调URL
   → HandleEvent 落 wechat_followers：mp_account_id=代理/中心号, open_id=运营者,
     bound_tenant_id=<tenantID>, is_operator=1
   → 绑定完成：此后该企业的业务通知/学堂上新，推送给"绑定到本企业的关注者"
```
- 绑定身份是**企业运营者**（is_operator=1），不是 C 端客资 → **不落 leads**。
- scene 用 `bind_<tenantID>`（语义比旧 `ops_` 更准；兼容期同时识别 `ops_`，见 §6.3）。
- 一个企业可有多名运营者绑定（多 open_id，同 bound_tenant_id）。

---

## 3. 现状盘点

### 3.1 已具备、可直接复用的地基（质量良好，勿重写）
- **access_token**：`stable_token` + 按 appid 进程内缓存 + 提前 5 分钟过期 + 双检单飞（多实例安全）。
- **WXBizMsgCrypt 收发加解密**：AES-256-CBC、PKCS7（32 字节块）、`msg_signature` 校验、明文/安全模式自动兼容、回复加密**跟随入站**（`callback.go`，含 `callback_test.go` 往返测试）。
- **带参二维码**：临时码 30 天有效 + 按 `appid:scene` 缓存 29 天（防限频/耗配额）+ 非认证号回落静态图。
- **模板消息发送**：`client.go:sendTemplateMessage`。
- **自定义菜单引擎**：草稿→校验（≤3 一级/≤5 二级/UTF-8 字节限）→ `cgi-bin/menu/create` 下发，`draft/published/failed` 状态机。
- **自动回复引擎**：subscribe/keyword(equal>contains,priority)/default，被动回复 5s 内匹配。
- **推送钩子模式**：各消费域自定义小接口 `WechatNotifier`，`app.go` 注入 `wechatMpSvc`，best-effort + 异步 goroutine + recover + 30s 超时（见 `metric/scheduler.go:202/689-690`、`batchpublish/service.go:102/575`、`app.go:902/905`）。
- **归属/白标解析**：`ResolveForTenant` / `resolveOwnerAgent` / `branding.ResolvePublisher`（同口径）。
- **商学院/公告**：单表 `announcements` 按 `category∈{notice,biz_school}` 分流；biz_school 在 portal 取"平台+代理并集"展示；node 联邦只读下发（`node_agents` 受众）。

### 3.2 关键错配（要调转）
- 推送/菜单/自动回复/推送开关 → 锚定 `ResolveTenantOwnAccount`（企业自有号），应改 `ResolveForTenant`。
- 菜单/自动回复配置 UI 只在 **portal**（企业端），应迁到 **admin/agent**（中心/代理端）。
- portal 的「我的公众号」配置企业自有号（AppID/Secret）→ 整层废弃。

### 3.3 能力缺口（要补）
- **推送事件覆盖不足**：仅 AI 测评报告/告警 + 批量发布完成接了推送。缺：
  1. 文章生成成功（`generation/service.go` Stream:551 / Generate:676）
  2. 自媒体单条发布成功/最终失败（`selfmedia/publish.go runPublish` 末尾、`service.go reconcile`）
  3. 媒体广场订单状态变化（`meiti/service.go Place:362 / applyExternalStatus`）
  4. 自动任务执行结果（`automationexec/service.go Run:246 MarkApproved / Run:302 MarkRun`）
  5. **运营学堂上新**（`announcement.Service.Create` 且 `category=biz_school`）
- **推送规则不可扩展**：当前用 Account 上的 `push_report_enabled/...` 三组列硬编码，新增事件就要加列。
- **菜单/自动回复多媒体**：仅文本（图文/图片回复未支持）；可作为后续增强。
- **商学院无推送联动 / 无统计**：纯前端轮询消费，缺"上新即通知"。

### 3.4 迁移基线
当前最高迁移号 **0143**（`0143_org_description_text`）。新迁移从 **0144** 起，严格递增。

---

## 4. 重构总体方案（一图）

```
                         ┌──────────────────────── 提供方（配置侧）────────────────────────┐
                         │  中心 admin-web (platform号)      代理 agent-web (agent号)       │
                         │  ── 公众号凭据 AppID/Secret/Token/AESKey                          │
                         │  ── 自定义菜单（迁入）                                            │
                         │  ── 自动回复（迁入）                                              │
                         │  ── 推送规则：事件→开关→模板ID（新 wechat_push_rules 表）          │
                         │  ── 运营学堂内容创作（biz_school 公告，已存在）                    │
                         │  ── 关注者/绑定企业 看板（按 bound_tenant_id 分组）               │
                         └───────────────┬──────────────────────────────────────────────────┘
                                         │  ResolveForTenant(tenantID) 解析"应关注号"
                                         ▼
   业务事件 ──WechatNotifier──►  wechatmp.Service.Notify*  ──模板消息──►  绑定到本企业的关注者(is_operator=1)
   (文章/媒体/自动任务/测评/学堂上新)        │                                          ▲
                                         │                                          │ 扫 bind_<tenantID> 关注
                         ┌───────────────┴──────── 消费方（企业客户 portal）──────────┴───────┐
                         │  「运营学堂」单入口：                                              │
                         │   ① 关注上级公众号 + 绑定本企业（带参二维码）                      │
                         │   ② 阅读运营学堂知识/资讯/公告（biz_school 并集，已存在）           │
                         │   ③ 接收偏好（可选：本企业可勾选想收哪些通知）                     │
                         │   ✗ 不再配置企业自有号（废弃）                                     │
                         └──────────────────────────────────────────────────────────────────┘
```

---

## 5. 数据模型变更（迁移 0144 起）

### 5.1 新增 `wechat_push_rules`（推送规则表，替代硬编码列）
> 单一事实源：每个**代理/中心号** × 每类**事件**一行，决定是否推送、用哪个模板、附加参数。
```sql
-- 0144_wechat_push_rules.up.sql
CREATE TABLE wechat_push_rules (
  id              BIGINT NOT NULL AUTO_INCREMENT,
  mp_account_id   BIGINT NOT NULL,                 -- 指向 wechat_official_accounts(代理/中心号)
  event_type      VARCHAR(40) NOT NULL,            -- 见 §7 事件枚举
  enabled         TINYINT(1) NOT NULL DEFAULT 0,
  template_id     VARCHAR(64) NOT NULL DEFAULT '', -- 微信后台已审核模板ID
  threshold_int   INT NOT NULL DEFAULT 0,          -- 告警类阈值(如评分线);非告警事件忽略
  extra_json      JSON NULL,                       -- 预留(如指定跳转路径模板/字段映射覆盖)
  created_at      DATETIME NOT NULL,
  updated_at      DATETIME NOT NULL,
  PRIMARY KEY (id),
  UNIQUE KEY uniq_account_event (mp_account_id, event_type)
);
-- 数据迁移：把 wechat_official_accounts 现有三组开关回填成行
--   report → event_type='metric_report'   alarm → 'metric_alarm'   batch → 'publish_batch_done'
INSERT INTO wechat_push_rules (mp_account_id,event_type,enabled,template_id,threshold_int,created_at,updated_at)
SELECT id,'metric_report',push_report_enabled,report_template_id,0,NOW(),NOW()
  FROM wechat_official_accounts WHERE report_template_id<>'' OR push_report_enabled=1;
-- (alarm/batch 同理；threshold_int 取 alarm_score_threshold)
```
> 旧的 `push_*_enabled / *_template_id / alarm_score_threshold` 列**保留一个版本**（标注 deprecated），
> 待新表稳定后用 0146 删除（避免一刀切风险）。

### 5.2 `wechat_followers` 微调
- 复用现有列（`bound_tenant_id`、`is_operator`、`scene_value`）。
- 新增 `bound_at DATETIME NULL`（绑定到企业的时间，便于看板/审计），可选。
- 语义变更（非 schema）：在**代理/中心号**上，`is_operator=1` 表示"企业运营者(已绑定企业)"。

### 5.3 `wechat_official_accounts`
- 不再使用 `owner_type='tenant'` 写入路径（**冻结**；见 §14 兼容）。
- `push_*` 列 → deprecated（被 5.1 取代）。

### 5.4 商学院/公告
- 复用 `announcements`（含 `category`、`audience`）。
- 新增可选列 `wechat_pushed TINYINT(1) DEFAULT 0` + `wechat_pushed_at DATETIME NULL`
  （biz_school 内容是否已推送过微信，防重复群发；幂等）。

### 5.5 企业级通知偏好（可选，推荐）
> 若采纳"企业可自选想收哪些通知"（见待决策 D3），新增：
```sql
CREATE TABLE wechat_tenant_prefs (
  tenant_id   BIGINT NOT NULL,
  event_type  VARCHAR(40) NOT NULL,
  enabled     TINYINT(1) NOT NULL DEFAULT 1,
  PRIMARY KEY (tenant_id, event_type)
);
```
推送判定 = 代理/中心号 `wechat_push_rules.enabled` **且** 企业未关闭该类（默认开）。

---

## 6. 后端改造

### 6.1 解析挂载点调转（核心、低风险）
在 `wechatmp/push.go` 与 `menu_reply.go` 中，把以下函数内部的
`ResolveTenantOwnAccount(tenantID)` 改为 `ResolveForTenant(tenantID)`：
- `OperatorQRCodeForTenant`（→ 生成"关注上级号 + 绑定本企业"的带参码）
- `Notify*`（报告/批量/告警，以及 §7 新事件）
- 菜单/自动回复 CRUD 改为面向 **owner（agent/platform）账号**（见 6.4，路由从 portal 迁 admin/agent）

> `WechatNotifier` 接口签名**不变**（`Notify*(ctx, tenantID, ...)`），故 `app.go` 注入与各消费域**零改动**；
> 仅 `wechatmp` 内部把"读哪个号、读哪条推送规则"换成上级号 + `wechat_push_rules`。

### 6.2 推送主路径（重写 push.go 的取数逻辑）
```
func notify(ctx, tenantID, eventType, fields, jumpPath):
    acc := ResolveForTenant(tenantID)                       // 上级代理/中心号
    if acc==nil || acc.AccountType!=service || 无secret: return
    rule := getPushRule(acc.ID, eventType)                  // wechat_push_rules
    if rule==nil || !rule.enabled || rule.template_id=='': return
    if 启用企业偏好 && tenantPrefDisabled(tenantID,eventType): return
    token := getAccessToken(acc)
    followers := where(mp_account_id=acc.ID AND bound_tenant_id=tenantID AND subscribed=1 AND is_operator=1)
    for f in followers (分页，去掉 100 硬上限): sendTemplateMessage(token, f.OpenID, rule.template_id, jumpURL, fields)
    记录 wechat_push_log(可选，见 6.5)
```

### 6.3 关注绑定（HandleEvent 增强）
- 在**代理/中心号**回调里，scene `bind_<tenantID>`（兼容旧 `ops_<tenantID>`）→ `is_operator=1, bound_tenant_id=<tenantID>`。
- 扫码绑定**校验 tenant 存在且归属该号**（`resolveOwnerAgent(tenantID)` 解析出的号 == 当前回调号），
  防伪造 scene 把自己绑到别家企业（补 §现状 gap"scene 不校验 tenant 存在"）。
- `owner_type='tenant'` 的旧分支保留只读兼容，不再新建。

### 6.4 菜单/自动回复迁到 owner 账号
- 新增服务方法：`GetMenuForOwner / SaveMenuForOwner / PublishMenuForOwner / DeleteMenuForOwner(ownerType, agentTenantID)`，
  及 `*AutoReplyForOwner(...)`；内部按 `GetByOwner(ownerType, agentTenantID)` 取号。
- handler：在 admin（platform）、agent（自身 agent）下挂 menu/autoreply 路由；**portal 撤下**这些写路由。
- 自动回复可内置"运营学堂"关键词 → 返回 portal 学堂链接（把知识入口也铺到对话里）。

### 6.5 推送可观测（推荐，补现状 gap"模板消息无发送记录"）
新增 `wechat_push_log(id, mp_account_id, tenant_id, event_type, open_id, ok, err, created_at)`，
便于排障/重试与"已推送"判定。best-effort 落库，不阻断主流程。

### 6.6 新事件接线（各消费域，沿用 WechatNotifier 模式）
每个域定义/扩展自己的小接口，在 `app.go` 注入 `wechatMpSvc`，**异步 + recover + 超时**：

| 域 | 收敛点 | 新增接口方法 |
|---|---|---|
| generation | `service.go` Stream:551 / Generate:676 文章落库后 | `NotifyArticleGenerated(ctx,tenantID,title,kind,articlePath)` |
| selfmedia | `publish.go runPublish` 末尾(status→success/failed) | `NotifySelfMediaResult(ctx,tenantID,platform,title,ok,reason,listPath)` |
| meiti | `service.go applyExternalStatus` 状态翻转 | `NotifyMediaSquareStatus(ctx,tenantID,title,platform,statusText,listPath)` |
| batchpublish | `service.go:575`（已接）+ 失败汇总 | 复用 `NotifyBatchPublishDone` |
| automationexec | `service.go Run:302 MarkRun` 全链路完成 | `NotifyAutomationDone(ctx,tenantID,taskName,total,success,failed,path)` |
| metric | `scheduler.go:689-690`（已接，仅改内部解析为上级号） | 复用 `NotifyReportReady/NotifyScoreAlarm` |
| announcement | `Service.Create` 且 category=biz_school | `NotifySchoolNewContent(ctx,audience,title,category,path)` |

> 注意：新增推送都要做**去抖/限频**（如自媒体一篇多平台 → 单条汇总，而非每平台一条；
> 媒体广场状态机多次翻转 → 仅在关键终态推送），避免刷屏。

---

## 7. 推送事件目录（完整清单 + 模板策略）

### 7.1 事件枚举（`event_type`）
| event_type | 触发 | 默认建议 | 跳转 |
|---|---|---|---|
| `article_generated` | 文章生成成功 | 关（量大，按需开） | portal 文章详情 |
| `selfmedia_result` | 自媒体发文成功/最终失败（按篇汇总多平台） | 开 | portal 发布明细 |
| `media_square_status` | 媒体广场订单：已安排/已发布/已退稿 | 开（仅终态） | portal 发布明细 |
| `publish_batch_done` | 批量自动发布整批完成 | 开 | portal 文章列表 |
| `automation_done` | 自动任务全链路完成（生成+发布） | 开 | portal 自动任务 |
| `metric_report` | AI 测评报告生成完成 | 开 | portal 测评报告 |
| `metric_alarm` | AI 可见度评分低于阈值/为 0 | 开（阈值可配） | portal 测评报告 |
| `school_new` | 运营学堂上新（biz_school 公告发布） | 开 | portal 运营学堂 |

### 7.2 模板消息策略（**关键，省审核**）
微信模板消息需后台逐个审核 `template_id`。**不要一事件一模板**（要审 8 个）。
推荐**少量可复用通用模板**，事件填充通用字段：

- **T1 业务进度通知**（`first / keyword1=事项 / keyword2=对象 / keyword3=结果 / remark`）
  → 复用于 `article_generated / selfmedia_result / media_square_status / publish_batch_done / automation_done`。
- **T2 数据与风险告警**（`first / keyword1=品牌 / keyword2=任务 / keyword3=评分 / remark`）
  → 复用于 `metric_alarm`（`metric_report` 可并入 T1 或单列）。
- **T3 运营学堂上新**（`first / keyword1=标题 / keyword2=分类 / keyword3=时间 / remark`）
  → 复用于 `school_new`。

> 配置 UI 上仍按"事件"开关，但 `template_id` 允许多个事件**指向同一模板**（默认就这么填）。
> 这样代理/中心只需在微信后台申请 **2~3 个模板**即可覆盖全部事件。

### 7.3 "知识/信息"的下发通道
"通知"用模板消息（短、结构化、带链接）。"知识/信息"（运营学堂正文）走：
1. **菜单入口**：代理/中心号自定义菜单内置"运营学堂"→ VIEW 跳 portal 学堂页（网页承载长内容）。
2. **上新模板推送**（`school_new`）：新内容发布 → 推一条"学堂上新《标题》"+ 链接。
3. **（后续可选）图文群发**：服务号 1 条/天上限，适合重要资讯；非首期。
> 即"知识正文留在 portal 运营学堂；公众号是通知 + 入口"。

---

## 8. 自定义菜单 & 自动回复（迁到 agent/center）

- **配置方**：中心（admin-web，platform 号）、代理（agent-web，自身 agent 号）。portal 不再配置。
- **菜单**：复用现有 `wechat_menus` + 引擎；建议三端共用 `WechatMenuEditor.vue` 组件（从 portal 迁出到共享/各端）。
  推荐预设按钮：`运营学堂`(VIEW→portal 学堂) / `AI 测评`(VIEW→portal 测评) / `联系我们`(CLICK→自动回复)。
- **自动回复**：复用 `wechat_auto_replies` + 匹配引擎；被关注回复引导"绑定企业"、关键词"学堂/报告/帮助"返回对应链接。
- **节点形态**：node 上的 admin 即代理本地后台，可配置该号的菜单/回复（本地 DB），与中心隔离。

---

## 9. 运营学堂（商学院）内容下发与 WeChat 联动

- **创作**：admin/agent 在「商学院」发布 `category=biz_school` 公告（已存在），`audience` 控制受众
  （`agent_customers / own_customers / direct_customers / node_agents`）。
- **消费**：portal「运营学堂」取"平台+代理并集"只读展示（已存在；本次把它作为公众号能力的门户落点）。
- **WeChat 联动（新）**：发布 biz_school 内容 →（去重 `wechat_pushed`）→ 解析 audience → 目标企业集合 →
  其在上级号上的绑定关注者 → 推 `school_new` 模板（标题+分类+链接）。
- **统计（可选）**：阅读/点击回流，补现状"无消费统计"gap。

---

## 10. 三端 UI 重排（职责矩阵）

| 能力 | admin-web（中心） | agent-web（代理） | portal-web（企业客户「运营学堂」） |
|---|---|---|---|
| 公众号凭据(AppID/Secret/Token/AESKey/类型/名称) | ✅ platform 号 | ✅ 自身 agent 号 | ❌（废弃企业自有号） |
| 回调URL/Token 接入指引 | ✅ | ✅ | ❌ |
| 自定义菜单 | ✅（迁入） | ✅（迁入） | ❌ |
| 自动回复 | ✅（迁入） | ✅（迁入） | ❌ |
| 推送规则(事件→开关→模板) | ✅（新表） | ✅（新表） | （只读查看 or 偏好开关，见 D3） |
| 运营学堂内容创作(biz_school) | ✅ | ✅(own_customers) | ❌ |
| 关注者/绑定企业看板(按 bound_tenant 分组) | ✅ | ✅ | ❌ |
| **关注上级号 + 绑定本企业(带参码)** | — | — | ✅ 核心 |
| **阅读运营学堂内容** | — | — | ✅ 核心 |
| 通知偏好(可选) | — | — | ✅（D3 采纳时） |

- **portal**：`WechatOpsView`（运营中心）重构为「运营学堂」：上半"关注+绑定"卡 + 下半"学堂内容"列表/详情。
  删除 `wechatMp/WechatMpView.vue`（企业自有号配置）、portal 的菜单/回复编辑器。
- **admin/agent**：`WechatMpView` 扩展为多 Tab：`公众号接入 | 自定义菜单 | 自动回复 | 推送规则 | 关注者`，
  复用从 portal 迁出的 `WechatMenuEditor / WechatAutoReplyEditor`。
- 前端设计须走仓库既定 6 个 skills（Vue3 + AntD 落地）。

---

## 11. 关注绑定时序（精确）

```
portal「运营学堂」加载
  GET /api/v1/portal/school/bind-qrcode
     → 后端 ResolveForTenant(tenantID) 得上级号
     → 生成 scene=bind_<tenantID> 带参码(缓存) ; 无号/未启用 → available=false(页面提示"上级未开通")
企业运营者扫码关注
  微信 → POST 回调到 上级号 callback URL(?bindingID=acc.ID)
     → 验签/解密 → HandleEvent
     → 校验 resolveOwnerAgent(tenantID 解 scene) 命中本号 → upsert follower(is_operator=1,bound_tenant_id)
     → BuildPassiveReply: 命中 subscribe 回复"✅ 已绑定[企业名]，将在此接收任务通知与运营干货"
此后任意业务事件
  域 → WechatNotifier.Notify*(tenantID) → push 主路径(§6.2) → 该企业绑定者收到模板消息
```

---

## 12. 节点 / 联邦与白标

- **白标命门**（保留）：代理旗下企业**只**解析到该代理号；代理未配则 portal 学堂"关注卡"显示"未开通"，
  **绝不回落平台号**（防平台品牌/二维码泄漏给代理白标客户、粉丝被吸入平台库）。
- **节点**：节点自带 DB 与 `wechat_official_accounts`，节点 admin 配置该代理在节点上的号；
  `ResolveForTenant` 在节点本地解析。商学院 `node_agents` 受众内容仍经联邦只读下发（已存在）。
- **多级代理**：现仅一层（代理之下即企业）。`resolveOwnerAgent` 不支持链式；本设计沿用单层，不引入多级。

---

## 13. 安全与多租户不变量（务必守住）

1. **密钥密文存储**：AppSecret / EncodingAESKey 经 master_key 加密，`json:"-"` 永不外泄；前端只看"是否已配置"。
2. **回调验签**：GET echostr 与 POST(明文/安全)签名校验；安全模式先验 `msg_signature` 再解密；常量时间比较。
3. **租户隔离**：推送只发"`bound_tenant_id` = 目标企业"的关注者；菜单/回复/推送规则按 `mp_account_id` 强隔离。
4. **scene 防伪**：绑定时服务端校验 tenant 归属命中当前回调号，不信任 scene 派生值越权绑定。
5. **best-effort**：所有推送/回调失败静默跳过 + 回 `success`，绝不拖垮 5s 响应或业务主流程；异步 goroutine 必 recover。
6. **内容防 XSS**：运营学堂正文纯文本渲染（保持现状，不引 v-html）。
7. **品牌变量化**：模板文案/学堂展示均按归属品牌（`ResolvePublisher`），禁硬编码"元序界 GEO"。
8. **去重幂等**：biz_school 推送用 `wechat_pushed` 防重复群发；事件推送可用 `wechat_push_log` 去重。

---

## 14. 兼容 / 迁移 / 废弃企业自有号

- **数据**：不物理删除 `owner_type='tenant'` 的历史行与其 followers；写入路径冻结，读路径保留只读（避免线上数据丢失/报错）。
- **前端**：portal 撤下"我的公众号(企业自有号)"配置与菜单/回复编辑入口；保留历史"我的获客号"客资数据查看（若有）只读，或并入 leads 既有页面。
- **leads via wechat_follow**：企业自有号关注落客资链路随之停用；leads 仍可来自官网表单/对话（不受影响）。
- **灰度**：可用企业开关/功能位控制"运营学堂"可见性；代理未配号时学堂只展示内容、隐藏关注卡。
- **回滚**：迁移 0144/0145 提供 down；`wechat_push_rules` 回填可逆；旧 `push_*` 列保留至 0146 才删。

---

## 15. 实施分期（里程碑）

- **M1 后端调转 + 推送规则表（0144）**：`ResolveForTenant` 调转 + `wechat_push_rules` + push 主路径重写 + 绑定增强。现有 3 类推送先跑通新链路。
- **M2 新事件接线**：文章生成/自媒体/媒体广场/自动任务/学堂上新 5 类事件 + 去抖限频 + `wechat_push_log`。
- **M3 admin/agent UI**：公众号多 Tab（接入/菜单/自动回复/推送规则/关注者），迁入编辑器。
- **M4 portal「运营学堂」重构**：关注绑定卡 + 内容消费；废弃企业自有号 UI。
- **M5 增强（可选）**：企业通知偏好、学堂阅读统计、图文群发、多媒体自动回复。
- 每个里程碑：`go build` + 单测通过；真号联调清单（见 §16）；按仓库规矩双写 release/source、重编 exe、重启。

---

## 16. 待决策项（需用户拍板）

- **D1 企业自有号(获客号)处置**：① 仅冻结写入+只读保留数据（推荐，稳）；② 彻底移除该层代码与数据。
- **D2 模板消息策略**：① 2~3 个通用模板复用（推荐，省审核）；② 每事件独立模板（语义清晰但要审 8 个）。
- **D3 通知偏好归属**：① 代理/中心统一配，企业只收（最简）；② 企业可在学堂勾选想收哪些类（推荐，体验好，+`wechat_tenant_prefs` 表）。
- **D4 运营学堂"知识"承载**：① 通知模板+链接到 portal（推荐）；② 额外做服务号图文群发（重，后置）。
- **D5 本轮范围**：① 仅交付本设计文档；② 设计 + 直接进入 M1/M2 实现。

### 真号联调清单（认证服务号必需）
- 模板消息：需在微信后台申请并审核通过 T1/T2/T3 模板，回填 `template_id`。
- 带参二维码 / 自定义菜单：需认证服务号；订阅号/未认证号回落静态码、无模板消息。
- 回调 URL + Token（+ 安全模式 EncodingAESKey）在微信后台配置并通过验签。
