# 改造计划:删除平台规则发文 + 支付/双货币/代理分账体系

> 版本:草案 v1 · 日期 2026-05-31
> 范围:① 删除"平台规则发文"(体系A) ② 超管支付接口 ③ 双货币(算力值/余额) ④ 代理角色 + 套牌 + 域名 ⑤ 阶梯差价 + 三方分账

---

## 0. 现状摸底结论(已逐行核验)

- **技术栈**:Go 单 binary(gin + gorm + golang-migrate,SQL 用 `embed.FS` 编进二进制)、双 Vue3 SPA(admin-web 超管 / portal-web 企业,AntdV + UnoCSS + Pinia + axios,经 `go:embed` 嵌入)、MySQL + Redis。
- **两套发文**:体系A(go-rod 浏览器自动发百家号/头条/搜狐/CSDN,靠 `publish_rules` + 浏览器步骤)与体系B(`chaojimeijie` 超级媒介,调第三方 API 按篇付费)并存,靠 `publish_records.platform_code` 区分,代码里已有 `ExcludedPlatformCodes=["chaojimeijie"]`。
- **支付 / 钱包 / 积分 / 差价**:全部从零,无任何相关表或代码。唯一相关:文章生成已记 token 数(落 `articles` 表)但未接扣费。
- **角色**:严格三角色 `super_admin`(tenant_id=0)/ `org_admin` / `org_user`(tenant_id>0)。无代理、无 `parent_agent_id`、无组织层级。
- **可复用地基**:企业认证审核流(`cert_*`)、`organizations.logo_url`、`themes`(白标 CSS 变量)、`sites.custom_domain` + **autocert 自动 HTTPS**、`storefront_enabled` 开关、impersonation(超管代入)、`pkg/crypto` AES-256-GCM(`api_providers.api_key_cipher` 模板)、`systemsettings` KV(5s 缓存)。

### ⚠️ 删除体系A的关键修正(与首轮探查不同)
| 对象 | 首轮误判 | 核验结论 |
|---|---|---|
| `infra/browser/`(go-rod) | 可删 | **必须保留**:`metric` 扫码登录+探针依赖 |
| `platform_accounts` 表 | 可删 | **必须保留**:`metric` 用它存扫码 cookie(`metric/service.go` `GetWithCookies`) |
| `cmd/captcha-probe` | 体系A工具 | **保留**:是 metric 的豆包验证码 PoC |
| `proxy/` 代理池 | 仅体系A | **待核验**:metric 也跑浏览器,可能用 proxy_pool;不用才删 |
| 已应用迁移(0029/0031/0037-0047) | 删文件/改空 | **禁止**:迁移文件不可变,改了会破坏 prod 迁移链。用**新迁移 0048 前向删表** |

---

## 1. 资金与计费模型(核心 — 已按你的 4 项决策定型)

你的决策:① **单一资金池 + 分账** ② 加价 **逐级累加** ③ 算力值 **消耗量按层级加价**(兑换率固定) ④ **彻底删除**体系A。

### 1.1 两种货币
| 货币 | 单位(内部存储) | 充值来源 | 用途 |
|---|---|---|---|
| **余额** | `BIGINT` 分(避免浮点) | 仅超管支付通道充值 | ① 购买算力值 ② 媒体广场发文扣费 |
| **算力值** | `BIGINT` 整数 | 用余额按**全局固定兑换率**购买(如 1元=1算力值,可配) | 文章生成、图片生成扣费 |

> 对用户只展示"算力值/余额",**绝不暴露 token / 模型名**(遵循既定约束)。

### 1.2 算力值:消耗量按层级加价(你选的方案)
兑换率全局统一,差价做在"每个动作消耗多少算力值",按**消费方所处层级**取不同档位:

| 档位 | 谁设置 | 含义 | 文章示例 | 图片示例 |
|---|---|---|---|---|
| 成本档 `cost` | 超管 | 平台底价(分账中归平台) | 8 | 3 |
| 超管→代理档 `agent` | 超管 | 代理的"进货价",代理利润基线 | 10 | 4 |
| 超管→直客档 `direct` | 超管 | 超管直属企业客户消耗 | 12 | 5 |
| 代理→企业客户档 `agent_customer` | 各代理(≥ 自己的 `agent` 档) | 代理旗下企业客户消耗 | 15 | 6 |

**分账(逐级累加)**:
- 直客生成 1 篇文章 → 扣 12 算力值。分账:平台成本 8、**超管利润 12−8=4**。
- 代理旗下企业客户生成 1 篇 → 扣 15 算力值。分账:平台成本 8、**超管利润 10−8=2**、**代理利润 15−10=5**。
- 利润按固定兑换率折算成"钱"记入对应账本(超管收益 / 代理可提现收益)。

### 1.3 媒体广场:价格区间阶梯加价(余额计费)
媒体底价来自 `chaojimeijie_resources.price/video_price/trend_price`(DECIMAL 元)。加价规则按**底价所在区间**分档,每档可选**绝对值(+0.5元)或百分比(+50%)**。

| 规则 | 谁设置 | 基数(逐级累加) |
|---|---|---|
| 超管→代理 | 超管(通用,可按代理覆盖) | 媒体底价 |
| 超管→直客 | 超管(通用) | 媒体底价 |
| 代理→企业客户 | 各代理 | **代理进货价**(= 底价 + 超管→代理加价) |

**示例**(某媒体底价 1.50 元):
- 超管→代理规则 `[1-2元:+0.50]` → 代理进货价 = 2.00。
- 超管→直客规则 `[1-2元:+1.00]` → 直客价 = 2.50。
- 代理→企业规则 `[?:+0.50]`(基数=代理进货价 2.00) → 企业客户价 = 2.50。
- 直客发文付 2.50:分账 平台付超级媒介 1.50(真实成本出账)、超管利润 1.00。
- 代理旗下企业发文付 2.50:分账 平台 1.50、超管利润 2.00−1.50=0.50、代理利润 2.50−2.00=0.50。

### 1.4 资金流向(单一资金池 + 分账)
```
企业客户 ──真实充值(仅超管通道)──► 余额(超管资金池,记为对该租户的预付负债)
余额 ──固定兑换率──► 算力值(仅改记负债标签,不产生利润)
消费(发文/生成)─► 按层级算最终价/消耗量,扣余额或算力值,同一事务内写"分账明细":
        成本→平台   超管加价→超管收益   代理加价→代理"可提现收益"
代理提现 ──► 提现申请 → 超管审批 → 线下/通道打款(一期人工,记账闭环)
```
- 代理**不碰真实收款**,只看收益与提现 ⇒ 天然满足"代理不能配支付接口"。

---

## 2. 数据库设计(全部走新迁移 `0048+`,禁改旧迁移)

### 2.1 改表(ALTER organizations / users)
```sql
-- 0048_agent_hierarchy.up.sql
ALTER TABLE organizations
  ADD COLUMN org_type      VARCHAR(20)     NOT NULL DEFAULT 'enterprise'  COMMENT 'enterprise|agent',
  ADD COLUMN parent_agent_id BIGINT UNSIGNED NOT NULL DEFAULT 0           COMMENT '0=超管直客;>0=所属代理租户',
  ADD KEY idx_parent_agent (parent_agent_id),
  ADD KEY idx_org_type (org_type);
-- users.role 扩展:新增 agent_admin/agent_user(代理后台用户);企业仍 org_admin/org_user(见 §4)
```

### 2.2 新表(分 domain)
| 表 | 用途 | 关键列 |
|---|---|---|
| `wallet_balances` | 余额钱包(每租户1行) | `tenant_id` UK, `balance_cents BIGINT`, `version BIGINT`(乐观锁), `updated_at` |
| `credit_balances` | 算力值钱包 | `tenant_id` UK, `credits BIGINT`, `version`, `updated_at` |
| `wallet_transactions` | 余额流水(只增) | `tenant_id`, `delta_cents`(±), `balance_after`, `biz_type`(recharge/buy_credit/media_publish/refund/agent_earning/withdraw), `ref_type`, `ref_id`, `memo`, `created_at` |
| `credit_transactions` | 算力值流水(只增) | `tenant_id`, `delta`(±), `credits_after`, `biz_type`(buy/consume_article/consume_image/refund), `ref_id`, `created_at` |
| `recharge_orders` | 充值订单 | `tenant_id`, `order_no` UK, `amount_cents`, `channel`(yipay/wechat/alipay/unionpay), `provider_order_no`, `status`(pending/paid/failed/expired), `pay_url`, `notify_raw`, `paid_at` |
| `payment_channels` | 支付通道配置(超管) | `code` UK, `enabled`, `display_name`, `gateway_url`, `merchant_id`, `secret_cipher`(AES-GCM,`json:"-"`), `extra_json`, `updated_at` |
| `pricing_rules` | 媒体广场价格区间加价 | `scope`(platform/agent), `scope_id`(0或代理tid), `target`(agent/direct/agent_customer), `tiers_json`([{min_cents,max_cents,type:fixed\|percent,value}]), `updated_at` |
| `credit_pricing` | 算力值各档消耗量 | `action`(article/image), `level`(cost/agent/direct/agent_customer), `scope_id`(0=超管设;代理tid=该代理设), `amount`, UK(action,level,scope_id) |
| `revenue_shares` | 分账明细(对账核心) | `event_type`(credit_consume/media_publish), `ref_id`, `payer_tenant_id`, `agent_tenant_id`, `gross_cents`, `platform_cost_cents`, `super_profit_cents`, `agent_profit_cents`, `created_at` |
| `agent_earnings` | 代理累计可提现(每代理1行) | `agent_tenant_id` UK, `total_cents`, `withdrawn_cents`, `available_cents`(派生), `version` |
| `withdrawals` | 代理提现申请 | `agent_tenant_id`, `amount_cents`, `status`(pending/approved/paid/rejected), `reviewer_id`, `note`, `created_at`,`paid_at` |
| `agent_brandings` | 代理套牌品牌 | `agent_tenant_id` UK, `brand_name`, `logo_url`, `theme_tokens_json`, `subdomain` UK, `custom_domain` UK, `domain_verified_at` |

> 金额一律 `BIGINT` 分;媒体底价(DECIMAL 元)在扣费时换算成分。`version` 列用于乐观锁兜底,主路径用 `UPDATE ... WHERE balance_cents>=? ` + `RowsAffected` 防超扣。

### 2.3 删表(新迁移前向删除)
```sql
-- 0048_drop_platform_publish_rules.up.sql(独立迁移)
DROP TABLE IF EXISTS platform_publish_rules;
-- platform_accounts 不删(metric 用);仅清理纯发布数据(如必要)
-- publish_records 不删(媒体广场用)
```

---

## 3. 后端 domain 设计

新增 domain(均仿 `chaojimeijie`/`imagejob` 范式:`models.go` + `service.go` + 可选 `repository.go`,构造注入 `*gorm.DB`/`*zap.Logger`,在 `app.go` 三处接线 + `registerRoutes` 挂路由):

| domain | 职责 |
|---|---|
| `wallet` | 余额读写、原子扣费/退款、买算力值、流水 |
| `credit` | 算力值读写、原子扣费/退款、流水 |
| `payment` | 支付通道配置(密钥加密)、`PaymentProvider` 接口 + 易支付/微信/支付宝实现、充值下单、回调验签 |
| `pricing` | 加价规则/消耗档 CRUD + **定价解析引擎**(给定 payer 解析最终价/消耗量并拆出三方金额) |
| `ledger` | 分账明细写入、代理收益累计、提现流程、对账查询 |
| `agent` | 代理-企业归属、代理建/审企业客户、代理可设范围校验 |
| `branding` | 套牌品牌 CRUD + **按 host 解析品牌**的 public 端点、子域名/自有域名分配(复用 autocert) |

### 3.1 原子扣费骨架(所有扣费点共用,基于现有 `db.Transaction` 风格)
```go
// 防超扣:UPDATE ... WHERE balance>=amount;RowsAffected==0 => 余额不足
func (s *Service) charge(tx *gorm.DB, tenantID, cents int64, biz string, refID int64, split RevenueSplit) error {
    res := tx.Model(&WalletBalance{}).
        Where("tenant_id = ? AND balance_cents >= ?", tenantID, cents).
        Update("balance_cents", gorm.Expr("balance_cents - ?", cents))
    if res.Error != nil { return res.Error }
    if res.RowsAffected == 0 { return ErrInsufficientBalance }
    // 写余额流水 + 分账明细 + 累加代理收益(同一事务)
    if err := tx.Create(&WalletTransaction{/*…*/}).Error; err != nil { return err }
    if err := tx.Create(&RevenueShare{/*…*/}).Error; err != nil { return err }
    if split.AgentProfitCents > 0 {
        if err := tx.Model(&AgentEarning{}).Where("agent_tenant_id=?", split.AgentTenantID).
            Update("total_cents", gorm.Expr("total_cents + ?", split.AgentProfitCents)).Error; err != nil { return err }
    }
    return nil
}
```
**不变量(必须单测)**:`gross = platform_cost + super_profit + agent_profit`;退款逆转余额并冲销分账;回调幂等(按 `order_no`+目标状态去重);并发 100× 扣费不出现负余额。

### 3.2 三个扣费挂载点(已定位到行号)
| 动作 | 货币 | 生成前拦截 | 成功扣费 | 失败退款 |
|---|---|---|---|---|
| 文章生成 | 算力值 | `article.go` handler 调 `Stream()` 前查算力值是否够 | `article/service.go:146` `db.Create(a)` 成功后(同事务追加扣费) | `generation/service.go` 流式 error 且已落库时补偿 |
| 图片生成 | 算力值 | `imagejob/service.go:137` `Submit()` 入口查余量 | 提交时**预扣**(`:176` Create 后) | `run()` 标 failed(`:406`/`:250`)时退款 |
| 媒体广场 | 余额 | `chaojimeijie/service.go:215` `Place()` 入口按总价查余额 | `:285` 落 pending 时**锁价预扣**(价已存 `OrderExtra.Price`) | `RejectOrder`(`:659`)/ `markExternalFailed`(`:387`)退款 |

> 媒体广场扣费时机:**下单锁价预扣**,驳回/外部失败退款(避免审核后涨价/欠款)。文章按"落库即扣",图片按"提交预扣、失败退款"。

### 3.3 定价解析引擎(`pricing.Resolve`)
输入 payer 的 `tenant_id`(→查 `org_type`/`parent_agent_id`),输出最终价/消耗量 + `RevenueSplit{platform_cost, super_profit, agent_profit, agent_tenant_id}`:
- payer 直客(`parent_agent_id=0`)→ 用 `direct` 档/规则,agent_profit=0。
- payer 属代理 → 先算代理进货价(`agent` 档/规则),再叠加该代理的 `agent_customer` 规则;拆出超管、代理两段利润。

---

## 4. 角色权限设计(代理)

### 4.1 当前角色(回应你要的"介绍现状")
- `super_admin`(tenant_id=0):`/api/v1/admin/*`,全局跨租户。
- `org_admin`/`org_user`(tenant_id>0):`/api/v1/portal/*`,经 `TenantGate` 锁本租户;handler 用 `claims.TenantID` 覆盖请求体。

### 4.2 代理实现方式(已定:独立 agent-web SPA + 专属角色)
- **三 SPA / 三 Cookie / 三路由组**(扩展现有 admin+portal 双模式):
  - `super_admin`(tid=0)→ admin-web → `/api/v1/admin/*` → `geo_admin_token`
  - `agent_admin`/`agent_user`(tid>0,org_type='agent')→ **agent-web(新增)** → `/api/v1/agent/*` → `geo_agent_token`
  - `org_admin`/`org_user`(tid>0,org_type='enterprise')→ portal-web → `/api/v1/portal/*` → `geo_portal_token`
- 新增 `//go:embed agent-web/dist`,`spa.go` 加 `/agent/*` 路由;`auth` 新增 `agent` 登录渠道(校验用户所属 org 的 org_type='agent')。
- `org_type` + `parent_agent_id` 仍保留(标识代理租户、企业归属)。
- 归属与隔离:
  - 代理建企业客户 → 强制 `parent_agent_id = caller.tenant_id`,新 org 的 org_type='enterprise'。
  - 代理审核/查看 → 仅限 `parent_agent_id = caller.tenant_id` 的客户。
  - 超管建客户 → 可指定 `parent_agent_id`(或 0=直客)。
  - **代理路由组 `/api/v1/agent/*` 不含任何支付配置端点**(支付仅在 admin 组),从路由层杜绝代理配支付。

### 4.3 权限矩阵(目标)
| 能力 | 超管 | 代理 | 企业(org_admin) |
|---|---|---|---|
| 配置支付通道 | ✅ | ❌ | ❌ |
| 设"对代理/对直客"差价 | ✅ | ❌ | ❌ |
| 设"对自己企业客户"差价 | ✅(全局兜底) | ✅(自己客户) | ❌ |
| 建/审企业客户 | ✅(全部) | ✅(仅自己名下) | ❌ |
| 套牌品牌/Logo、分配域名 | ✅ | ✅(自己品牌) | 受品牌约束 |
| 提现 | — | ✅(申请) | ❌ |
| 充值/消费/看本企业账单 | ✅ | ✅ | ✅ |

---

## 5. 白标(套牌)与域名

- **品牌按 host 解析**:portal-web 加载时调 public 端点 `GET /api/v1/public/branding?host=<域名>` → 由 `agent_brandings.subdomain/custom_domain` 命中代理品牌(logo/名称/主题色),未命中回落平台默认。这样代理客户访问 `agentX.平台域/自有域` 即见代理品牌(真正的套壳),与登录无关。
- **二级域名**:平台主域配置泛解析 `*.平台域 → 服务器`;代理分得 `agentX.平台域`。**自有域名**:代理 CNAME 到平台,复用现有 `sites` 的 autocert(HTTP-01 自动签 HTTPS)签发证书。
- 主题复用 `themes` 表的 CSS 变量机制;品牌信息覆盖 `organizations.logo_url` 之上(代理级 > 企业级 > 平台默认)。

### 5.1 P5 落地记录(已完成)
- 后端 `domain/branding`:`agent_brandings`(0054)+ CRUD + `ResolveByHost`(自有域名/二级域名)+ `ResolveForTenant`(按企业归属代理解析,供后端生成内容)+ DNS 校验 + `AllowsHost`(autocert 放行)。
- autocert `Config.Extra ExtraHostPolicy`:站点自定义域名(需 ICP)**或**代理已校验自有域名,均放行签证书。
- **全站品牌变量化**(用户强调"全部品牌信息做成变量,含 AI 测评报告"):
  - **AI 测评报告 PDF**:出品方名/Logo/页脚/版权由 `MetricHandler.pdfBranding(tenantID)` 经 `ResolveForTenant` 取代理品牌,覆盖平台默认。
  - **portal-web**:`stores/branding.ts` 按 `window.location.host` 调 `/public/branding` 解析;主壳侧栏、登录页(logo/标题/页脚)、浏览器标题、AntDV 主题色(`colorPrimary`)、HomeView、SignupView 全部联动;清除残留硬编码"元序界 GEO"。
  - **agent-web**:新增「品牌与域名」设置页(品牌名/Logo/主题色 + 二级域名 + 自有域名 CNAME 校验)。
- 接线:`public GET /branding`;`agent /branding`(GET/PUT)、`/branding/subdomain`、`/branding/custom-domain`(+`/verify`);`admin GET /brandings`(只读总览)。

---

## 6. 支付(超管配置 银联/微信/支付宝/易支付)

- **抽象**:`PaymentProvider` 接口 `{ CreatePay(order) (payURL,providerNo,err); VerifyNotify(req) (orderNo,status,err) }`。通道配置存 `payment_channels`,商户密钥用 `pkg/crypto` AES-GCM 加密(仿 `apiprovider.api_key_cipher`,`json:"-"` 不外泄)。
- **充值流程**:portal 发起充值 → `recharge_orders`(pending)→ Provider 取 payURL/二维码 → 用户支付 → Provider 异步回调 `POST /api/v1/public/payment/notify/:channel` → 验签 → 幂等地置 paid + 加余额 + 写流水。
- **实现深度(已定:一期原生四通道全做)**:四个 `PaymentProvider` 实现一次到位:
  - **微信支付 Native**:统一下单(v3)→ 返回二维码;回调用 APIv3 密钥 + 平台证书验签。
  - **支付宝 当面付/电脑网站支付**:`alipay.trade.precreate`/`page.pay`;RSA2 验签。
  - **银联**:银联全渠道网关支付(网关跳转 + 后台通知验签);需商户号 + 证书。
  - **易支付**:聚合通道(MD5 签名 + 异步 notify),作为备选/兜底通道保留。
  - ⚠️ **依赖你方提供各通道商户资质**:微信商户号+APIv3密钥+证书、支付宝 appid+RSA2私钥+支付宝公钥、银联商户号+证书、易支付 pid+key。缺哪个则该通道仅留配置位、暂不启用。
- 失败/超时:订单 30 分钟过期(惰性);回调验签失败拒绝并记录;回调按 order_no+状态幂等。

---

## 7. 前端改动

每新增页:`router/index.ts` + `layouts/MainLayout.vue` 菜单 + `api/*.ts` + `views/*.vue`(超管配置页仿 `AdminSettingsView.vue`)。

**admin-web(超管)新增**:支付通道配置、差价规则(媒体区间档 + 算力值各档)、兑换率、充值订单/流水查询、分账对账、代理管理(建代理、指派归属)、提现审批。
**agent-web(新增第三 SPA · 代理专用)**:我的企业客户(建/审/列表)、对客户的差价设置、收益与提现、套牌品牌/Logo/域名设置、代理自己的钱包/账单。结构镜像 portal-web(router + layout + api + views)。
**portal-web(企业)**:钱包余额/算力值、充值、买算力值、账单流水;媒体广场/订单页展示"最终价(已含差价)";删除体系A入口。门户品牌按 host 解析(代理客户见代理套牌)。

---

## 8. 删除清单(体系A · 含修正)

**彻底删除**
- 后端目录:`domain/publishrule/`、`domain/platform/browserpub/`、`domain/publishqueue/`
- handler:`handlers/publishrule.go`;裁剪 `handlers/platformaccount.go`(仅留 metric 所需)、`handlers/admin_publish.go`(去发布审核)
- 前端:admin `PublishRulesView/PlatformPoolView/PublishReviewView` 及其 `api/publishRules.ts`/`platformPool.ts`;portal `PlatformAccountsView` 及 `api/platformAccounts.ts`;清理路由与菜单引用
- 迁移:**新增** `0048_drop_platform_publish_rules`(DROP 表),不动旧迁移

**改造保留**
- `publish/service.go`:删发布/审核/重试/取消方法,留列表/查询/进度/快照(媒体广场用 `publish_records`)
- `automationexec/service.go`:删浏览器发布循环(~L192-206)与 `pickAccountsByStrategy`,留 `placeMediaSquareIfConfigured`
- `automation/`:留模板管理,简化 `publish_mode`
- 前端混合列表 `AdminPublishRecordsView`/`PublishRecordsView`:改为只显示媒体广场记录

**保留勿动**:`infra/browser/`、`platform_accounts` 表、`cmd/captcha-probe`、`metric/`、`chaojimeijie/`、`media/`
**待核验**:`proxy/`(metric 是否用 proxy_pool;不用才删)

---

## 9. 实施阶段(建议顺序,逐阶段可独立验收 + 单测)

| 阶段 | 内容 | 验收 |
|---|---|---|
| **P0 拆除体系A** | 按 §8 删除/改造 + 0048 删表迁移 + 前端清理 + 重建双 SPA 与 binary | 媒体广场、metric、自动任务不受影响;无死路由/死菜单 |
| **P1 货币地基** | `wallet`/`credit` domain + 余额/算力值表 + 原子扣费/退款 + 流水 + 买算力值(固定兑换率) | 并发扣费不超扣;流水可对账;不变量单测通过 |
| **P2 支付充值** | `payment` domain + **原生四通道(微信/支付宝/银联/易支付)** + `recharge_orders` + 回调验签幂等 + 超管支付配置 UI + 企业充值 UI | 走通"充值→回调→余额到账";密钥密文存储 |
| **P3 代理体系** | `org_type`/`parent_agent_id` + `agent_admin/agent_user` 角色 + **agent-web SPA** + `/api/v1/agent/*` + 代理建/审客户 + 超管代理管理 UI | 三 SPA 各就位;归属隔离正确;代理无支付权限 |
| **P4 差价 + 分账** | `pricing` 解析引擎 + `credit_pricing`/`pricing_rules` + 三扣费点接入分账 + `ledger`(收益/提现) + 配置 UI | 示例数算对;分账金额闭合;退款冲销 |
| **P5 套牌 + 域名** | `branding` domain + 按 host 解析 + portal/agent 动态品牌 + 子域名/自有域名(autocert) | 不同域名显不同品牌;HTTPS 自动签发 |
| **P6 代理独立部署** | 发布包(agent node mode)+ 节点↔中心联邦(license/API key + 算力/媒体/支付/分账 全走中心 API)+ 节点本地内容库 | 节点可独立部署白标;消费回中心计量;支付回中心收款分账;离线降级与对账 |

> 每阶段结束需:`go build` + `go test ./...`、双 SPA `npm run build`、按 `docs/deployment.md` 打包;P0 单独成 PR 便于回归。

---

## 10. 关键风险与规避
1. **金额浮点误差** → 全程整数分;媒体 DECIMAL 仅作底价源,扣费即转分。
2. **并发超扣** → `UPDATE…WHERE balance>=amount` + `RowsAffected` 主路径,`version` 乐观锁兜底,全程事务。
3. **支付回调重复/伪造** → 验签 + 按 `order_no`+状态幂等去重。
4. **误删 metric 依赖** → 严守 §8 保留清单,P0 后专测 metric 与媒体广场。
5. **迁移链断裂** → 只新增前向迁移,绝不改已应用迁移;up/down 配套。
6. **代理越权** → 所有代理写操作强制 `parent_agent_id=caller.tenant`,服务端校验不信前端。
7. **不暴露 token/模型** → 计费按"算力值固定消耗"展示,UI 不出现 token/模型名。

---

## 11. 已定架构决策
- **代理控制台**:**独立 agent-web SPA**(第三个 Vue 应用 + `go:embed` + `/api/v1/agent/*` + `agent_admin/agent_user` 角色 + `geo_agent_token`)。
- **支付深度**:**一期原生四通道全做**(微信 Native / 支付宝当面付 / 银联网关 / 易支付),依赖你方提供各通道商户资质。
- **代理部署形态**:**中心租户型 + 独立节点型 并存**(代理可选,见 §12)。
- **算力/媒体/支付全中心化**:独立节点的算力值/媒体广场回调中心 API 计量,客户支付回中心收款再分账;**资金模型维持「单一资金池 + 分账」不变**。
- **独立部署 = P6**(发布包 + 联邦化),建在 P1-P5 中心能力之上;**P0-P5 不受本次改动影响**。

## 12. 部署形态与代理独立部署(P6)

**两种代理形态并存(代理可选)**:
- **中心租户型**:代理是中心实例里的 `org_type='agent'` 租户,用 agent-web(见 P3)。
- **独立节点型**:代理拿"发布包"在自己服务器/域名/库上部署一套(天然白标、内容数据本地)。

**核心原则:中心是资金与能力的唯一权威,节点是白标前台 + 本地内容。**
- **资金模型不变**:仍是「单一资金池 + 分账」(Q1 原结论,Q3 确认维持)。无论中心租户还是独立节点,企业客户的真实支付都回**超管中心收款通道**,中心按差价分账(成本→平台、超管加价→超管、代理加价→代理可提现)。代理不配支付。
- **算力值/媒体广场中心代供**:独立节点不配 LLM key / 超级媒介账号;节点的文章生成、图片生成、媒体广场发文都**回调超管中心 API** 计量扣费(扣中心钱包/算力值)。超管在批发价上赚差价。
- **本地内容与存储(节点侧)**:节点**自带存储**——文章正文、知识库、官网、**上传的图片/封面等媒体文件**(`storage/uploads` 等)、节点自己的企业客户,全部存在**代理服务器本地**(数据不出代理,私有化卖点)。中心**不存**节点的内容与媒体文件。仅钱包/算力值/分账/支付/授权以**中心为准**(节点通过中心 API 读写计量)。
  - 推论:算力值/媒体广场回调中心时,只传**计量所需的最小信息**(用量、扣费凭据),生成结果与媒体文件落回节点本地存储;中心不持有节点客户的内容。
- **联邦化要点(P6 核心难点)**:节点↔中心的身份与额度联邦——节点用 license/API key 向中心鉴权;客户身份与算力值/余额以中心为源,节点调中心"扣费 / 充值跳转 / 分账"API;网络抖动需降级与对账。

**为何 P6 放最后**:节点要消费的中心 API(算力、媒体、钱包、支付、分账、授权)必须先在 P1-P5 建好;P6 = 在中心 API 之上加「节点客户端 + 发布包打包(agent node mode)+ 授权校验」。因此 P0-P5 不受本次改动影响,资金模型也不变。

### 12.1 超管后台「一键打包发布包」(用户要求)
- 超管在 admin-web 后台**一键打包**独立节点发布包,并能**下发更新**(版本化分发),免去手工编译/拷贝。
- 设计要点:
  - **打包内容**:`geo-server`(node mode 编译产物,含 embed 的三端 dist)+ 节点 `config.example`(指向中心 API + 占位 license)+ 迁移 + 启动脚本(Windows `.ps1` / Linux `.sh`)+ 版本号 + 校验和(sha256)。
  - **触发方式**:`POST /api/v1/admin/release/build`(异步任务,产出 `release/geo-node-<version>.zip`);`GET /api/v1/admin/release/versions` 列已构建版本;节点侧 `GET /api/v1/node/release/latest`(带 license 鉴权)拉取更新包 + 校验和做增量/全量更新。
  - **下发更新**:节点定时/手动向中心查最新版本号,比对本地版本 → 拉包 → 校验 sha256 → 替换二进制并重启(保留本地 `storage/` 与 `config`)。
  - **安全**:发布包不含任何中心密钥;license/API key 节点首启时填;打包过程在超管服务器侧,产物仅对已授权代理可下载。
  - 依赖:需要可用的 Go 工具链或预编译流水线;若中心实例无编译环境,退化为"上传预编译产物 → 中心仅做版本登记 + 分发"。

### 12.2 P6 落地记录(已完成)
- **P6.1 节点授权**:`node_licenses`(0055)+ 超管签发/吊销/列表(密钥仅签发时明文一次)+ `middleware.NodeLicense`(校验 `X-Node-License` → 注入 agent_tenant_id)。admin-web「独立部署」页。
- **P6.2 发布包(中心现编现打)**:`node_releases`(0056)+ `ReleaseService` 交叉编译 geo-server(纯 Go,已验证 linux/amd64 + `-ldflags -X`)→ 组包(二进制 + 节点 config 模板 + 启动脚本 + VERSION + README)→ zip + sha256;异步 + 串行化。admin:`/node/release/{status,build,:version/download}`;节点:`/node/release/latest`(上报版本+回连)、`/:version/download`。
- **P6.3 联邦计量(中心代供 + 批发)**:中心 `/api/v1/node/*`(license 鉴权):`account` / `credit/consume` / `media/publish` / `recharge` / `refund`。`pricing.ChargeNode*` 按**代理进货档(LevelAgent)批发扣代理中心额度**,超管赚 进货档−成本;代理对其客户的加价在节点本地实现(中心不结算代理分润)。`node.FedClient` 节点侧 SDK + node 模式启动连通性自检。
- **中心对接 URL 超管管控(强约束)**:节点对接基础地址**不在 config 暴露**,由超管在打包时通过 `-ldflags -X …/node.compiledCentralAPI=<url>` **编译进二进制**,默认 `https://www.yxjai.cn`,打包弹窗可覆盖。代理无法修改中心地址。
- **节点端扣费接入(已落地)**:`pricing.Service` 内按 `nodeMode` 分流——`CheckCreditEnough/ChargeCreditConsume/ChargeMediaPublishTx/RefundByRef` 在 node 模式转调 `FedClient`(扣中心代理批发额度 + 分账),本地不扣本地钱包/算力;中心模式 `nodeMode=false` 走原逻辑(三处扣费点一行未改,零风险)。`app.go` 在 `mode==node` 时 `EnableNodeMode(fed)`。
  - 注:三个扣费调用点(article.go / imagejob / chaojimeijie)无需改动;失败路径的 `RefundByRef` 在中心对未扣费记录是安全 no-op。
  - 现场联调待验证项(需 节点↔中心 双实例):①媒体 `ChargeMediaPublishTx` 在本地事务内发起中心网络调用(低频可接受,后续可改为事务前置/补偿);②节点对其客户的本地计费/限额(代理本地业务,中心只按代理批发计量);③内容/媒体落节点本地存储。

### 12.3 独立节点最终架构(用户确认,**P6 后续主线**)
**一句话**:独立节点 = 白标前台 + **本地一切**(内容/测评/代理IP池/系统依赖),**只有「算力 + 资金」计量回中心**;且本地内容**全部支持上报中心供超管查阅**。非独立部署的代理仍全在中心,超管直接查阅,无需特殊处理。

**节点本地(不回中心做)**:
1. **内容存储本地**:企业知识库、文章、图片(及上传媒体)全部存节点本地库/磁盘。
2. **AI 测评本地跑**:`metric` 用 go-rod 浏览器自动化,**非常吃性能,必须在节点本地执行**,绝不回超管主控。
3. **代理 IP 池本地**:节点**自带 proxy 池**(测评/采集用),不取中心 `proxies`。
4. **系统依赖本地**:embedding/onnxruntime 等由节点本地承载。
5. **节点端运维控制台**:节点需要类似超管控制台的 **代理IP池管理 + 系统状态/系统依赖管理**(镜像 admin-web 的 `ProxyPoolView` + `SysStatusView`),供节点运营者自管。
6. **节点安装向导**:独立节点首启需要类似中心的**安装向导**(填 DB/Redis/站点/管理员 → 写 config + 建表 + install.lock),复用 `domain/install` 与 admin-web `InstallView`,node 模式下走节点自己的向导(中心地址已编译固化,无需填)。

**只回中心(中心唯一权威)**:算力消耗计量、资金(余额/算力)计量与分账、授权(license)、发布包下发。**测评的 LLM/算力消耗也要计量回中心**(当前缺,见下)。

**节点 → 中心 上报(供超管查阅)**:除资金/算力计量外,**内容元数据(知识库/文章/图片/测评记录)上报中心**,超管可在中心查阅各节点内容概况(只读查阅,不持有原文亦可按需拉取)。

### 12.4 三方评审暴露的待修问题(超管/代理/企业 视角,2026-05-31)
**资金正确性(高优先,先修)**:
- **可提现额度未隔离**:`agent_earnings` 表(设计 §2.2)实际**未建/零引用**;分账收益与充值进货本金同进 `wallet_balances.balance_cents`,`RequestWithdrawal` 直接扣总余额 → **代理可把进货本金当收益套现**。需建 `agent_earnings`(或基于 `revenue_shares` 聚合)并限额。
- **`RefundByRef` 无幂等**:同 ref 二次调用会重复退款。需加去重/唯一约束。
- **node 漏费**:文章/图片"生成后扣费",node 模式扣费失败仅 Warn 不补偿;`CheckCreditEnough` 在 node 只判"中心 credits>0"不看实际消耗量。
**独立节点缺口(对应 §12.3,大面积未实现)**:
- 节点**自带 proxy 池**:`proxy`/`metric` 无 node 分流,节点测评拿不到代理。
- **metric 测评未接计费**、无 metric 维度 node 计量端点 → 节点测评算力中心收不到钱。
- node 模式下 `AgentGrantToCustomer`/`credit.BuyCredits`/`payment.Recharge` **未分流**,节点上代理钱包为 0 → 给客户充值/自助进货失效。
- 节点端缺 **代理IP池管理 / 系统状态** 控制台;agent-web 缺「独立部署(下载发布包/查看 license)」入口。
- 内容本地化 + **上报中心查阅** 机制未建。
**数据一致性/安全**:`tenant.Update` 全字段覆盖可改 `org_type`/`parent_agent_id`(应白名单);`node_licenses.license_key` 明文存(建议存哈希);定价档位无 `cost≤agent≤direct`、`agent_customer≥agent` 跨级校验。
**品牌/文案**:`LoginView` 版权、`branding` 兜底名、metric PDF 出品方兜底仍硬编码"元序界 GEO"(独立部署应零平台痕迹);发布包 README 仍提 `central_api`(已废弃,误导)。

### 12.5 三方评审整改 + T2 落地记录(已完成)
**T0(已修)**:① portal 停止泄露模型/token(Article/SSE/metric insight 脱敏 + ai_generated 派生);② 媒体外部退款退还企业余额 + RefundByRef 幂等;③ 品牌彻底变量化(/public/branding 回平台默认 + --g-primary 全联动 + 去硬编码);提交 e207a02 / 99b1516 / 6809fdf。
**T1(已修)**:可提现收益隔离(AvailableEarnings,防本金套现)+ 定价跨档校验;tenant.Update 复核为白名单安全(误报);提交 67c365e。
**T2 独立节点(6 项全做,逐项提交 38c87c8→f4923f6)**:
- T2-1 节点安装向导:compiledMode 编译期固化 + 向导填 license + 写 node 段。
- T2-2 节点端控制台:node 构建隐藏中心专属菜单(支付/差价/独立部署/代理管理),保留 代理IP池/系统状态/Provider/企业客户 等(复用现有 admin-web + 节点自有 DB)。
- T2-3 测评接计费:action=metric,StartTask 充upfront 扣费(node 自动回中心计量),杜绝漏费;PricingView 增 metric 档位。
- T2-4 节点中心额度:/node/buy-credits + 节点 /admin/node-account(查额度/充值跳转/买算力,经 FedClient 代理中心)。
- T2-5 内容本地化+上报:node_content_reports(0057)+ node 周期上报内容统计,超管「节点内容概况」查阅;内容本体不出节点。
- T2-6 license 哈希存储 + 代理端「独立部署」下载发布包入口。
**三残留已处理(Workflow 深挖 + 对抗式复核 + 二次人工复核,提交 6968cfa)**:
- **media 事务外扣费**:node 模式改"先建记录→事务外回中心扣费→失败 markExternalFailed 留痕+幂等退款(不物理删,保对账锚点)";central 模式事务原子逐字不变(pricing 加 IsNodeMode/ChargeMediaPublishNode)。
- **automation/batchtask 脱敏**:batchtask provider_id/model→`json:"-"`;automation 用 `templateView` 投影对外脱敏(嵌入 Template + 屏蔽两字段,其余透传)**且从 Update map 移除这两列**——避免响应剥字段后编辑保存把配置清零(复核 agent 漏判、二次复核修正)。
- **联邦契约静态审计**(单实例下"双实例联调"的最大可行验证):对抗复核**发现并修复一个真实 bug** —— node 模式 article/image/metric 扣费曾共用 `node{lic}:credit` refType,三表自增 id 必然碰撞导致退款错配/漏退/代理多扣;已改为 refType 带 action(`node{lic}:{action}`)、Refund kind 放行 action 级、RefundByRef node 分支按本地 refType 精确映射,扣费/退款一一对应。
- **仍待 staging**:node↔中心**真实双实例联调**(需两套运行实例+DB,非本环境可做;契约已静态核验一致,代码两端对称且编译通过)。属部署联调活动,非代码缺陷。
