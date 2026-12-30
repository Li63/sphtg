# 改造计划:节点模式"充值即扣代理"(预付费额度 + 消费核销)

> 版本:草案 v1 · 日期 2026-06-05
> 范围:把【独立节点(node)模式】下"代理给客户充值"从**无限充值 + 消费时才扣代理**,改为**充值时即扣代理中心额度 + 消费时核销(不二次扣代理)**。中心模式不改。
> 关联:本文是 [`refactor-plan-billing-agent.md`](./refactor-plan-billing-agent.md) 的后续补丁,沿用其双货币/三方分账地基。

---

## 0. 背景与问题(已逐行核验,含行号)

系统有两种部署形态,"代理为客户充值"走**完全不同的两条路径**:

| | 中心模式(代理在中心) | 节点模式(代理独立部署) |
|---|---|---|
| 充值入口 | `/api/v1/agent/customers/:id/topup` → `AgentGrantToCustomer`(`pricing/service.go:688`) | `/api/v1/agent/*` 被中间件一刀切 404(`app.go:1645-1651`);实际走 `/api/v1/admin/orgs/:id/wallet/adjust` → `AdminAdjust`(`pricing/service.go:735`) |
| 充值时扣代理? | **扣**:原子 `wallet.DeductTx`/`credit.DeductTx` 代理,不足回滚(有界) | **不扣**:`AdminAdjust` 仅对客户 `DepositTx`/`AddTx`,**无对手方** = 本地凭空增发(无限充值) |
| 消费扣谁 | 扣**客户**自己;代理经 `settleTx` 赚差价利润(`AgentProfitCents` 入代理钱包) | 扣客户本地 + `fed.ConsumeCredit` 回中心扣**代理中心批发额度**(`ChargeNodeCreditConsume`,`service.go:632`) |
| 代理真实付费点 | 充值时 | 消费时 |

**结论**:用户"无限充值、消费时才扣代理"的判断**对节点模式成立**(对中心模式不成立——中心模式已是充值即扣)。

**重要澄清——平台目前并不亏钱**:节点消费经中心 serve-time 扣代理中心额度(`node.go:421` `nodeBillCharge`),代理中心额度归零即 402 拦截、本地扣费回滚。所以**平台/超管不会因"无限充值"而损失**。问题在于:① 代理可"超卖"(账实分离);② 客户可能持有"不可用"额度(代理中心欠费时);③ 账本不透明。本改造是把节点从**后付费(按消费计量)升级为预付费(充值即占额度)**,属产品/现金流模型升级。

---

## 1. 目标与已定决策

把节点"代理→客户充值"对齐中心模式语义:**充值即扣代理中心额度、有界、不可超卖**;消费不再二次扣代理。

已与产品确认的 5 项决策:

| # | 决策点 | 选定 |
|---|---|---|
| D1 | 存量额度(已凭空发给客户、代理从未付费给中心) | **一次性赦免认账**(写入预扣池,不补扣代理;平台认历史) |
| D2 | 代理中心额度不足以充值/补缴 | **硬拒绝**(必须先充中心账户,不允许透支/挂账) |
| D3 | 改造资产范围 | **算力(credit) + 余额(media cents)都改** |
| D4 | 中心预扣池粒度 | **按客户(per-customer)**:每客户硬上限 + 可审计 |
| D5 | 消费时"零售−批发"差价利润 | **保留**:消费时回中心把差价利润结给代理中心钱包 |

---

## 2. 关键修正:充值只能 1:1 扣,不能"按批发额度锁定"

初版评审方案设想"充值时把客户充值额折成**批发档**占用预扣池"。**此路不通**:

- 客户持有的是**零售算力**,且**可跨动作自由花**;每个动作的零售/批发差价还不同(文章 10→12、图片 4→5、测评 15→18……)。
- 同样 1200 零售额度,客户拿去发文章(批发 1000)还是生成图片(批发 960)对应的"批发成本"**不确定**。
- 因此"充值时按批发额度扣代理"**折算不出来**——这正是原系统把扣费放在消费时的根因(那时才知道动作、才知道批发价)。

**正确原语**(与中心模式 `AgentGrantToCustomer` 一致):

- **充值**:1:1 扣代理中心**零售**额度(给客户 N,就扣代理中心 N),定义清晰、天然有界、不依赖动作。
- **消费**:本地扣客户(零售)+ 中心**核销**该客户预扣池 `used += 零售`,并把**差价利润**(零售−批发)结进**代理中心钱包**(入账,**非二次扣**)。

**经济等价性验证**(以文章为例:成本 8、批发 10、零售 12 算力):
- 充值 1200:代理中心算力 −1200。
- 消费 100 篇:客户本地 −1200(0);中心给代理钱包 +`CreditsToCents(12−10)`×100 = 200 算力值折现;中心记超管利润 (10−8)×100=200 折现。
- 代理净支出 = 1200 算力 − 200 折现 = **1000 = 批发价**,与现状完全等价。
- 平台净 = 收 1200 − 付代理 200 = 1000;成本 800;超管利润 200。✅ 守恒。

附带改进:代理差价利润从现在"节点本地、提不出来的幽灵钱包"转为**中心可提现收益**(`revenue_shares` + `AvailableEarnings`,`service.go:901`)。

媒体(cents)同理:零售 = 底价 base + 平台对代理加价 agentMk + 代理对客户加价 custMk;充值 1:1 扣代理中心余额(零售 cents),消费核销 used_cents += 零售,差价利润 custMk 结代理、超管利润 agentMk。

---

## 3. 资金模型(三条链路 × 两种资产)

记号:`G` = 充值额(零售,算力或 cents);`R` = 单次消费零售额;`W` = 单次消费批发额;`M = R − W` = 代理差价利润。

### 3.1 充值(节点 → 中心 saga)
1. 节点新入口 `GrantCustomer`(节点本地 admin = 代理运营者)→ `fed.AllocateToCustomer(customerLocalID, credits, cents, refID)`。
2. **中心同一事务**:
   - 硬校验代理中心额度(D2):`credit.DeductTx(agentID, G_credits)` / `wallet.DeductTx(agentID, G_cents)`,不足 → 402、整笔失败、节点不入账。
   - UPSERT `node_customer_allocations`:`alloc_credits += G_credits`、`alloc_cents += G_cents`。
   - 写一行 `revenue_shares` 类型 `grant_reserve`(幂等键载体,复用 `nodeChargeAlreadySettled`)。
3. 中心成功后,**节点本地事务**:`credit.AddTx`/`wallet.DepositTx` 给客户本地入账(复用 `BizGrantIn`)。
4. 节点本地入账失败(极罕见)→ `fed.GrantRefund(refID)` 回中心退预扣池 + 退代理额度。

### 3.2 消费(节点本地 + 中心核销结利润)
1. 节点本地(沿用现状):扣客户本地额度(零售 `R`)+ 本地 `settleTx`。
2. 中心核销(取代现 `ChargeNodeCreditConsume` 的"扣代理批发"):
   - 条件 UPDATE `node_customer_allocations SET used_credits = used_credits + R WHERE alloc_credits − used_credits >= R`(RowsAffected==1;不足 → 402,节点冲销本地扣费)。
   - `wallet.DepositTx(agentID, CreditsToCents(M))`(**给代理结差价利润**,D5)。
   - 写 `revenue_shares`(`PayerTenantID`=客户本地 id,`AgentTenantID`=代理,`AgentProfitCents`=折现 `M`,`SuperProfitCents`=折现 `W−cost`)。
3. **关键**:代理中心**算力/余额**全链路只在 §3.1 充值扣一次;§3.2 只对**预扣池表**做 `used+=` 和对**代理钱包**做 `+利润`,**绝不再** `DeductTx(agentID)` 算力。→ 结构上不可能双扣。

### 3.3 退款(消费失败 / 媒体驳回)
1. 本地:`refundLocalByRef` 退客户本地额度(不变,`service.go:817`)。
2. 中心:`used -= R`(退回预扣池,额度重新可用)+ 反向冲销代理差价利润(claw back `M`)。**绝不退到代理可提现余额**(防额度逃逸套现)。
3. 充值撤销(代理撤回给客户的充值,仅未消费部分)→ §3.1 step4 的 `GrantRefund`。

---

## 4. 数据模型(中心库新增)

```sql
-- 新迁移文件(遵守 golang-migrate 纪律:不改已应用迁移;DSN 带 multiStatements)
CREATE TABLE node_customer_allocations (
  id              BIGINT      NOT NULL AUTO_INCREMENT,
  license_id      BIGINT      NOT NULL,                 -- 节点 license
  agent_tenant_id BIGINT      NOT NULL,                 -- 归属代理(冗余,便于审计/对账)
  customer_local_id BIGINT    NOT NULL,                 -- 节点本地客户租户 id
  alloc_credits   BIGINT      NOT NULL DEFAULT 0,       -- 累计充值(零售算力)
  used_credits    BIGINT      NOT NULL DEFAULT 0,       -- 累计核销(零售算力)
  alloc_cents     BIGINT      NOT NULL DEFAULT 0,       -- 累计充值(零售 cents,媒体)
  used_cents      BIGINT      NOT NULL DEFAULT 0,
  version         BIGINT      NOT NULL DEFAULT 0,
  created_at      TIMESTAMP   NULL,
  updated_at      TIMESTAMP   NULL,
  PRIMARY KEY (id),
  UNIQUE KEY uk_license_customer (license_id, customer_local_id)
);
```

不变式(每 license × customer):`used_credits <= alloc_credits`、`used_cents <= alloc_cents`。
代理总账守恒:`代理中心算力可用 + Σ(alloc_credits − used_credits)` 在充值/消费间守恒(消费只搬 alloc→used,不动代理可用)。

---

## 5. 代码改动清单(按文件)

| 文件 | 改动 |
|---|---|
| `internal/infra/db/migrations/00XX_*.sql` | 新增 `node_customer_allocations` 表 |
| `internal/domain/pricing/models.go` | 新增 `NodeCustomerAllocation` 模型 |
| `internal/domain/pricing/service.go` | 新增 `ReserveAllocation`(充值扣代理+建池)、`SettleAllocation`(消费核销+结利润)、`ReleaseAllocation`(退款回池);**改** `ChargeNodeCreditConsume`/`ChargeNodeMediaPublish` 从"扣代理"→"核销池"(`service.go:632/664`);**改** `ChargeCreditConsume` 节点分支(`service.go:522`)与 `ChargeMediaPublishNode`(`service.go:87`):消费成功后调 `fed.Settle*`(语义变核销)而非扣费;**改** `RefundByRef` 节点分支(`service.go:784`)按 refType 分流(grant 退代理额度 / 消费退池);新增 `NodeGrantToCustomer`(节点侧 saga 驱动) |
| `internal/app/handlers/node.go` | `NodeFedHandler` 新增 `AllocateToCustomer`/`SettleConsume`/`GrantRefund` 端点;**改** `ConsumeCredit`/`PublishMedia` 走核销;serve-time `nodeBillCharge`(`node.go:421`)改为"核销该客户预扣池"(需节点带 `customer_local_id`) |
| `internal/app/handlers/node.go` | `NodeAccountHandler` 新增 `GrantCustomer`(节点本地 admin 给客户充值,替代 `AdminAdjust` 加钱) |
| `internal/domain/node/client.go` | `FedClient` 新增 `AllocateToCustomer`/`SettleConsume`/`GrantRefund`(走 `doIdempotent`);`ConsumeCredit`/`PublishMedia`/serve-time 请求体加 `customer_local_id` |
| `internal/app/handlers/node.go` 的 `nodeLLMReq` / image 请求 | 加 `BillCustomerID`(serve-time 核销需知客户) |
| `internal/app/app.go` | `adminG.POST("/orgs/:id/wallet/adjust")`(`app.go:987`)加 `if !isNode` 守卫(或见 §7);装配新的 `node-account/grant-customer` 路由 |
| `internal/app/handlers/tenant.go` | `AdminAdjust` 调用处:节点上禁止**正向**加钱(见 §7) |
| 节点前端 admin-web(node 构建) | "给客户充值"调新端点;展示客户"已分配/已用/剩余" |

---

## 6. 幂等与并发(复用现有基建)

- **充值** refType = `node{licenseID}:grant`,refID = 节点本地充值流水 id;经 `nodeChargeAlreadySettled`(`service.go:616`)+ `doIdempotent`(`client.go:189`)双层去重,重试不重复扣代理。
- **消费/serve-time/成功 consume** 三处共用 refType = `node{licenseID}:{action}` + refID = `BillRefID`(生成会话级稳定 id,`NewBillRefID`,`service.go:60`),三处对同一会话只核销一次池(沿用 `service.go:616` 净额判据)。
- **退款** 写反向 `revenue_shares`,已存在反向行则幂等跳过(`service.go:864`)。
- 池核销/充值扣减均用"**条件 UPDATE + RowsAffected**"防超扣/超核销,与 `credit.DeductTx`(`credit/service.go:201`)同范式。
- 命名空间隔离:`:grant` 与 `:article|image|metric|media` 互不重叠,充值核销与消费核销绝不串账。

---

## 7. 堵漏:节点禁止 `AdminAdjust` 正向加钱

`AdminAdjust` 本身是合法的超管调账工具(非缺陷),问题在于节点上它成了**唯一**的"给客户加钱"入口(因 `/agent/*` 被 404)。改造后给客户加钱的唯一入口收敛到必扣代理的 `GrantCustomer`。因此:

- 在 `app.go:987` 给 `/orgs/:id/wallet/adjust` 加 `if !isNode` 守卫;**或**在 `AdminAdjust` 增加 `nodeMode && (balanceCents>0 || credits>0)` → 拒绝(节点仅允许**减账/纠错**,正向加钱必须走 `GrantCustomer`)。
- 推荐后者(handler 层硬门禁 + 保留减账纠错能力)。

---

## 8. 防白嫖 / serve-time

现状:中心 serve-time(`nodeBillCharge`)先扣代理批发再服务 LLM,防节点白嫖中心 AI。改造后:

- 额度上界由**客户本地余额**(= 已预付额度)在节点本地把关(`CheckCreditEnough` 已查本地,`service.go:423`)。
- 中心 serve-time 改为**核销该客户预扣池**(`used += 批发? 或零售?`——见 §未决 U1)而非扣代理;池不足 → 402。需节点在 LLM/图片请求带 `customer_local_id`。
- 因平台已在**充值时**收到代理预付,serve-time 核销只是"用掉已付额度",平台不被白嫖。

---

## 9. 存量赦免迁移(D1)

- 上线即先生效 §7 堵漏,防边迁移边漏。
- 一次性脚本:对每个 license,把各客户当前本地 `credit_balances`/`wallet_balances` 余额写入 `node_customer_allocations`(`alloc = 存量`,`used = 0`,标记 `source=legacy_amnesty`),**不补扣代理**。
- 幂等:迁移 refID 固定、`nodeChargeAlreadySettled` 去重;落 schema 标记防重跑。
- **若目前尚无正式上线的独立节点 → 本节为 no-op**,直接按新模型建即可。

---

## 10. 失败与降级

- 充值 saga:中心成功 / 本地失败 → `GrantRefund` 回滚(对偶于 §3.1)。中心不可达 → 充值**硬失败**(D2 不透支;不本地排队,避免"本地有额度但中心未扣"窗口)。
- 消费核销:已服务 + 本地已扣,核销中心调用失败 → 沿用现 saga 冲销本地(`service.go:561` 同款)或重试(`doIdempotent`);不阻断用户拿到结果?**见 §未决 U2**(核销前置 vs 后置)。

---

## 11. 测试计划(重点覆盖资金守恒)

1. 充值:代理足额 → 扣代理、建池、客户到账;代理不足 → 402、无任何变更。
2. 消费:扣客户本地 + 池 used+= + 代理钱包 +利润;池不足 → 402 + 本地冲销。
3. **不双扣**:充值 N 后消费耗尽,断言代理中心算力只减 N(非 N+批发)。
4. 幂等:充值/消费/退款各重试 3 次,断言只生效一次(`doIdempotent` + ref 去重)。
5. 退款:消费失败 → 客户本地回退 + 池 used-= + 代理利润 claw back;断言额度不进可提现。
6. 堵漏:节点 `POST /orgs/:id/wallet/adjust` 正向加钱 → 拒绝。
7. 守恒对账:`代理可用 + Σ(alloc−used)` 充值前后相等;媒体 cents 同。

---

## 12. 上线顺序与回滚

1. 新迁移建表(向前,不改历史迁移)。
2. 部署中心新端点(`AllocateToCustomer`/`SettleConsume`/`GrantRefund`)——**向后兼容**:旧节点仍调旧 `ConsumeCredit`,中心保留旧路径直到所有节点升级。
3. §7 堵漏 + §9 赦免迁移(同一版本)。
4. 发新节点构建(`GrantCustomer` 入口 + 请求体带 `customer_local_id`)。
5. 全节点升级后,下线中心旧"扣代理批发"路径。
- 回滚:保留旧路径期内可回退节点构建;表与新端点向后兼容,不阻断旧流程。

---

## 13. 未决 / 需进一步定夺

- **U1**:serve-time / 消费核销,池 `used` 增量记**零售 R** 还是**批发 W**?
  - 记零售 R:与客户本地余额同口径,池=客户可花额度,直观;代理利润另由 `wallet.DepositTx(M)` 给。**推荐**。
  - 记批发 W:池=代理成本口径,但与客户本地余额不同步,易错。
- **U2**:消费核销**前置**(serve 前核销,防白嫖强)还是**后置**(serve 成功后核销,体验好、失败少扣)?现状是 serve-time 前置防白嫖 + 成功后 consume 幂等。建议沿用"前置核销 + 同 ref 幂等",失败按现 saga 冲销。
- **U3**:媒体(cents)与算力(credits)预扣池是否同表两套字段(本文方案)还是拆两表?本文用同表(`alloc_cents/used_cents` + `alloc_credits/used_credits`),减表数量。

---

## 14. 风险清单

1. 必须**删干净**消费链路对代理的扣减(`service.go:561` fed.ConsumeCredit 后的中心扣代理、`ChargeNodeCreditConsume` 650-655、`ChargeNodeMediaPublish` 673);漏一处即双扣。
2. 池锁定与核销**同口径**(§U1);媒体走 cents、算力走 credits,两套字段勿混。
3. 充值改跨中心同步 saga:中心不可达时节点不能充值(D2 取舍,需前端提示)。
4. `RefundByRef` 节点分支按 refType 分流改造,分支变多,需充分联调。
5. 计费时点从消费(后付费)改到充值(预付费),对已上线节点是**行为变更**,需对外沟通 + 灰度。

---

## 15. 实现落地说明(v1 与本草案的差异,2026-06-05 已编码)

落地时为「金额代码一次性安全落地、不在 serve-time 热路径大面积穿线」,做了一处工程取舍,**硬保证不变**:

- **预扣池按【代理】聚合,而非中心侧逐客户表**。新表 `node_prepaid_pool`(`agent_tenant_id` 唯一,`pool_credits`/`pool_cents`)+ `node_amnesty_seed`(按 `license_id` 赦免幂等)。
  - 原因:消费的防白嫖闸门在 serve-time(`nodeBillCharge`),中心此处只有 license→代理 + 动作、**无客户 id**。逐客户核销要把 `customer_local_id` 穿过约 10 个生成/LLM 文件;改用代理级池后,中心用「代理 + 动作」直接算零售价核销,**零 serve-time 穿线**。
  - **每客户硬上限**:由客户的**节点本地余额**把关(充值 1:1 入客户本地 + 入池;`pool = Σ各客户本地余额`,恒 ≥ 单客户本地,故池核销不会误拒、也不会被单客户超额)。
  - **逐客户审计**:充值在客户本地 `credit_transactions/wallet_transactions`(BizGrantIn)与代理中心扣减流水(BizGrantOut,RefID=会话号)均有记录;中心侧逐客户「已用」台账作为纯增量审计可后续叠加,不返工。
- **核销口径 = 客户零售价(U1 取零售)**,差价利润(零售−批发)在消费时由中心 `settleTx` 结入代理**中心钱包**(可提现);超管利润 = 批发−成本。
- **U2 取前置核销**:沿用 serve-time 预核销 + 成功后 consume 同 ref 幂等(`nodeChargeAlreadySettled`),失败按既有 saga 冲销。
- **关键代码**:`pricing/service.go` 的 `ReserveNodePrepaid`(充值扣代理+入池,硬拒绝)、`ChargeNodeCreditConsume`/`ChargeNodeMediaPublish`(改为 `deductPool*Tx` 核销 + 结代理利润,**删除原扣代理批发**)、`RefundNodeConsume`(退回池+回收代理利润)、`ReleaseNodePrepaid`(撤充)、`AmnestySeedPool`(赦免)、`NodeGrantToCustomer`(节点 saga);`AdminAdjust` 节点禁正向加钱;`CheckCreditEnough` 节点分支去掉「代理中心算力>0」误拒门槛(代理额度已前置入池)。

不变式:**代理中心算力/余额全链路只在充值时扣一次**;消费只动预扣池(另一张表)与代理钱包(入利润),结构上不可能双扣。

---

## 16. 深度审查与整改(2026-06-05,37 agent 对抗性审查)

多维对抗性审查(资金守恒/幂等/退款/鉴权)后,确认并修复以下真问题(被证伪/属既有约定的不改):

**已修(真问题)**
- **充值丢响应重试双扣代理**(高):原 refID 每次新生成,中心成功但响应丢失后用户重试→新 refID→重复扣代理。
  新增 `node_grant_record`(idem_key 唯一)幂等流水:前端每次开弹窗生成 idemKey、跨重试复用 → 绑定稳定 refID(中心按 ref 幂等)。saga 状态 pending/completed/rolled_back;本地入账与"标记完成"同事务原子(completed⟺已入账);并发同 idemKey 由记录行 FOR UPDATE + 中心池行 FOR UPDATE 双重串行化,只扣一次、只入账一次。
- **同 refID 并发双核销**(高,窄窗):`ReserveNodePrepaid`/`ChargeNodeCredit|MediaConsume` 事务起始 `ensurePoolRowLockedTx`(建零行+FOR UPDATE)串行化同一代理,破 REPEATABLE READ 快照陷阱。
- **serve-time 扣费后 AI 失败无中心兜底退款**(高):3 个 serve-time handler(LLM/Stream/Image)失败时 `nodeRefundServeCharge`→`RefundNodeConsume` 冲销(按 ref 幂等,与节点侧退款重复调用安全)。
- **归属护栏不足**(高):`NodeGrantToCustomer` 增 enterprise / parent_agent_id>0 / 未迁出 校验;`AgentGrantToCustomer` 加 nodeMode 守卫(纵深);`Reserve/ReleaseNodePrepaid` 加 agentID>0。
- **启动赦免与充值竞态双计入池**(高):移除启动自动赦免 goroutine,改为运维显式一次性触发(代理钱包页「赦免存量额度」按钮 → `/admin/node-account/amnesty-seed`),执行前无并发充值,合计准确。
- **错误码**(中):`ConsumeCredit`/`PublishMedia` 区分额度不足(402,确定性不重试)与故障(500,可重试)。

**已评估不改(误判/既有约定)**
- "消费没扣客户本地":误判。客户扣费在**节点本地** `ChargeCreditConsume` 分支(同零售额),池核销在**中心**,双账本,二者各扣一次,不变式 pool=Σ客户本地 成立。
- "super 取 max 舍入破坏等式":与中心既有 `ResolveCreditConsume` 完全一致(super 仅报表项,真实资金为整数算力池核销 + 分级利润),非本次回归。
- "release 后同 refID 再充双扣"(finding 8):净额法在 saga 重试中实为正确补偿(debit→refund→debit = 净一次),非双扣。

验证:go build + admin-web vue-tsc + 全量 go test 通过;新增 `node_prepaid_guard_test.go` 钉住两条护栏。
