package pricing

import (
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"go.uber.org/zap"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/yuanxujie/geo-system/internal/domain/credit"
	"github.com/yuanxujie/geo-system/internal/domain/node"
	"github.com/yuanxujie/geo-system/internal/domain/wallet"
)

// 复用底层不足错误,便于上层统一判断。
var (
	ErrInsufficientCredits = credit.ErrInsufficientCredits
	ErrInsufficientBalance = wallet.ErrInsufficientBalance
)

// Service 差价计费 + 分账编排。依赖 credit/wallet 做实际扣加;org 归属直接查 db。
//
// 独立节点(node 模式):扣费/退款/预检转调中心(fed),由中心扣代理批发额度 + 分账;
// 本地不再扣本地钱包/算力值(中心为唯一权威)。中心模式 nodeMode=false,走本地原逻辑。
type Service struct {
	db     *gorm.DB
	wallet *wallet.Service
	credit *credit.Service
	log    *zap.Logger

	nodeMode bool
	fed      *node.FedClient
	// exchangeGate 代理/节点级「名下客户余额兑换算力入口」总闸(app 装配期 SetExchangeGate 注入,可空);
	// node 形态 BuyCreditsNode 与企业自身 credit_exchange_enabled 取「与」。与 credit.exchangeGate 注入同一闭包(迁移0151)。
	exchangeGate func(tenantID int64) bool
	// refundOutboxStop 节点 fed 退款重试 loop 的停止信号(StartRefundOutbox 创建;nil=未启动)。
	refundOutboxStop chan struct{}
}

func NewService(db *gorm.DB, w *wallet.Service, cr *credit.Service, log *zap.Logger) *Service {
	if log == nil {
		log = zap.NewNop()
	}
	return &Service{db: db, wallet: w, credit: cr, log: log}
}

// EnableNodeMode 开启节点模式:扣费/退款转调中心。仅独立节点启动时调用。
func (s *Service) EnableNodeMode(fed *node.FedClient) {
	s.nodeMode = true
	s.fed = fed
}

// IsNodeMode 是否独立节点模式(供调用方决定是否走"事务外回中心扣费")。
func (s *Service) IsNodeMode() bool { return s.nodeMode }

// SetExchangeGate 注入代理/节点级「名下客户余额兑换算力入口」总闸(迁移0151):node 形态
// BuyCreditsNode 与企业自身 credit_exchange_enabled 取「与」。app 装配期与 credit.SetExchangeGate
// 注入同一闭包(节点分支读 node_credit_exchange_off)。传 nil 等价于无总闸。
func (s *Service) SetExchangeGate(fn func(tenantID int64) bool) { s.exchangeGate = fn }

// NewBillRefID 生成「生成会话」级稳定计费 id(白嫖根治用)。文章 id 要流末落库才有,故调用方在
// 生成前预生成此 id 作中心 serve-time 扣费 ref,贯穿:中心 serve-time 预扣 → 成功后本地扣费按同
// id 回中心(fed 幂等去重,不双扣)→ 失败按同 id 退款。取 crypto/rand 正 int63(碰撞概率可忽略,
// 与既有自增 refID 空间几乎不相交);极罕见的 rand 失败返回 0,调用方据此中止生成
// (绝不退化成无 ref 的免费调用,否则等于开了白嫖口子)。
func NewBillRefID() int64 {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return 0
	}
	v := int64(binary.BigEndian.Uint64(b[:]) >> 1) // 清最高位 → 非负
	if v == 0 {
		v = 1
	}
	return v
}

// RefundNodeServeCharge 节点生成失败时冲销中心 serve-time 对代理算力的预扣——白嫖根治的对偶:
// 既然「中心服务 LLM 即扣费」,失败就必须能退,否则失败生成也扣代理 = 误伤代理。
// 仅节点模式有意义(serve-time 预扣只发生在节点经中心代理时);中心模式 / fed 缺失 / refID 非法 → no-op。
// 中心按 (node{license}:{action}, refID) 幂等退款(已退或未扣均安全,可重复调用)。退款失败仅记日志:
// 节点重试或中心按 ref 对账兜底,不阻断用户拿到错误响应。
func (s *Service) RefundNodeServeCharge(action string, refID int64) {
	if !s.nodeMode || s.fed == nil || refID <= 0 {
		return
	}
	if err := s.fed.Refund(action, refID); err != nil {
		s.log.Warn("refund node serve-time charge failed, enqueue outbox retry",
			zap.String("action", action), zap.Int64("bill_ref", refID), zap.Error(err))
		// 失败不再吞:落 outbox 后台重试直至成功(中心按 ref 幂等),代理不再被永久少退。
		s.enqueueRefundOutbox(action, refID, err)
	}
}

// RefundNodeServeChargeN 对连续 ref [baseRefID, baseRefID+n) 各退一次中心 serve-time 预扣。
//
// 分段续写长文:每段一次 serve-time 预扣(ref=base+i)。生成整体失败 / 末段空产出被丢弃时,
// 调用方据此一次退掉相应段数的预扣,代理不被白扣。n<=0 / 非节点模式 → no-op(单段退款已判)。
func (s *Service) RefundNodeServeChargeN(action string, baseRefID int64, n int) {
	for i := 0; i < n; i++ {
		s.RefundNodeServeCharge(action, baseRefID+int64(i))
	}
}

// ChargeMediaPublishNode 节点模式媒体发文计费(事务外,因含中心 20s 网络调用)。saga 三步:
//
//	① 先扣【客户本地钱包】按客户应付价(底价 + 代理对客户加价)+ 记本地分账(代理收益入账);
//	② 再回中心扣【代理中心余额】按批发(中心按 model/resource 核真实底价,不信节点上报 baseCents);
//	③ 中心扣费失败 → 冲销①(RefundByRef),避免"客户扣了、代理没付中心"。
//
// tenantID=下单客户;modelID/resourceID 供中心核价防伪报。返回客户应付拆分(供展示/审计)。
//
// ⚠️ 钱流核心:本地扣客户 + 中心扣代理批发,代理赚差价(custMk)。须联调验证(客户余额/saga 退款/幂等)。
func (s *Service) ChargeMediaPublishNode(tenantID, providerID int64, modelID int, resourceID, baseCents int64, refType string, refID int64) (RevenueSplit, error) {
	if !s.nodeMode || s.fed == nil {
		return RevenueSplit{}, errors.New("pricing: ChargeMediaPublishNode 仅 node 模式可用")
	}
	split := s.ResolveMediaPrice(tenantID, baseCents) // 客户应付(底价 + 代理进货档 + 代理对客户加价)
	// ① 扣客户本地钱包 + 记本地分账(代理收益);按 ref 幂等。
	if err := s.db.Transaction(func(tx *gorm.DB) error {
		if settled, e := nodeChargeAlreadySettled(tx, refType, refID); e != nil {
			return e
		} else if settled {
			return nil
		}
		if _, e := s.wallet.DeductTx(tx, wallet.TxnInput{
			TenantID: tenantID, Cents: split.GrossCents, BizType: wallet.BizMediaPublish,
			RefType: refType, RefID: refID, Memo: "媒体广场发文扣费",
		}); e != nil {
			return e
		}
		return s.settleTx(tx, EventMediaPublish, refType, refID, tenantID, split)
	}); err != nil {
		return split, err // 客户本地余额不足 → 不下单
	}
	// ② 回中心扣代理批发(核销预扣池);上报本地实扣零售价 split.GrossCents,使池核销额==本地客户扣额(消除价表漂移)。
	// 失败则 saga 冲销①。
	if e := s.fed.PublishMedia(providerID, modelID, resourceID, baseCents, split.GrossCents, refID); e != nil {
		_ = s.RefundByRef(refType, refID)
		return split, e
	}
	return split, nil
}

// EnsureMediaBalance 媒体投放【下单前】的余额前置闸门:校验客户本地钱包余额是否够付本次投放的
// 客户应付价(ResolveMediaPrice.GrossCents,含底价+代理进货档+对客户加价)。
//
// 这是「发布前就对比消费与余额、判断能不能发」的显式判断点 —— 让 Place 在余额不足时【根本不建单】,
// 而不是先建单/先扣费失败后再清理(尤其堵住节点「先建单后扣费」遗留可审批孤儿单的根源)。中心/节点
// 统一适用:两种形态客户都从本地钱包付 GrossCents。这是 UX + 结构性防御,真正的并发资金安全仍由扣费
// 时的原子 DeductTx(WHERE balance_cents>=amount)兜底,二者不冲突(前置判定与原子扣减各司其职)。
//
// 余额不足返回 ErrInsufficientBalance;GrossCents<=0(异常配置)不在此拦,交由扣费层(DeductTx 的
// ErrInvalidAmount)处理,避免误把 0 价当成"可发"放行。
func (s *Service) EnsureMediaBalance(tenantID, baseCents int64) error {
	need := s.ResolveMediaPrice(tenantID, baseCents).GrossCents
	if need <= 0 {
		return nil
	}
	have, err := s.wallet.Get(tenantID)
	if err != nil {
		return err
	}
	if have < need {
		return ErrInsufficientBalance
	}
	return nil
}

// HasActiveCharge 判断某 (refType,refID) 是否仍存在【有效扣费】:正向分账与反向退款冲销求净额,>0 即"扣过
// 且未被退款冲销"。用于投放对账守恒守卫——已退款(净额<=0)的订单不得被上游回执静默翻成"已发布/已计费"
// (否则投放对外生效却净零扣费,平台白发)。中心/节点同源(只查本地 revenue_shares,与模式无关)。
func (s *Service) HasActiveCharge(refType string, refID int64) (bool, error) {
	var agg struct {
		NetCents   int64
		NetCredits int64
	}
	if err := s.db.Model(&RevenueShare{}).
		Where("ref_type = ? AND ref_id = ?", refType, refID).
		Select("COALESCE(SUM(gross_cents), 0) AS net_cents, COALESCE(SUM(gross_credits), 0) AS net_credits").
		Scan(&agg).Error; err != nil {
		return false, err
	}
	return agg.NetCents > 0 || agg.NetCredits > 0, nil
}

// ── 配置读写 ────────────────────────────────────────────────────────────────

func (s *Service) creditAmount(action, level string, scopeID int64) int64 {
	var p CreditPricing
	if err := s.db.Where("action = ? AND level = ? AND scope_id = ?", action, level, scopeID).First(&p).Error; err != nil {
		return 0
	}
	return p.Amount
}

// ListCreditPricing 列出某 scope 的档位(scopeID=0 为超管设的 cost/agent/direct)。
func (s *Service) ListCreditPricing(scopeID int64) ([]CreditPricing, error) {
	var rows []CreditPricing
	err := s.db.Where("scope_id = ?", scopeID).Order("action, level").Find(&rows).Error
	return rows, err
}

// SaveCreditPricing upsert 一个档位。带跨档大小关系校验:cost ≤ agent ≤ direct;
// 代理对客户档(agent_customer)≥ 平台代理进货档(agent),保证超管不亏、代理有正利润。
func (s *Service) SaveCreditPricing(action, level string, scopeID, amount int64) error {
	if amount < 0 {
		return errors.New("amount must be >= 0")
	}
	get := func(lv string, sid int64) int64 { return s.creditAmount(action, lv, sid) }
	switch level {
	case LevelCost:
		if a := get(LevelAgent, 0); a > 0 && amount > a {
			return errors.New("成本档不能高于代理进货档")
		}
	case LevelAgent:
		if c := get(LevelCost, 0); c > 0 && amount < c {
			return errors.New("代理进货档不能低于成本档")
		}
		if d := get(LevelDirect, 0); d > 0 && amount > d {
			return errors.New("代理进货档不能高于直客档")
		}
	case LevelDirect:
		if a := get(LevelAgent, 0); a > 0 && amount < a {
			return errors.New("直客档不能低于代理进货档")
		}
	case LevelAgentCustomer:
		// 与"该代理实际进货档"比较:优先其单独进货档(scope_id=scopeID),无则回落全局,
		// 避免代理设了更高的单独进货档后,客户档仍按全局校验通过而导致代理亏损。
		if a := s.agentCreditAmount(action, scopeID); a > 0 && amount < a {
			return errors.New("对客户档不能低于你的进货档(否则代理亏损)")
		}
	}
	return s.db.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "action"}, {Name: "level"}, {Name: "scope_id"}},
		DoUpdates: clause.AssignmentColumns([]string{"amount", "updated_at"}),
	}).Create(&CreditPricing{Action: action, Level: level, ScopeID: scopeID, Amount: amount}).Error
}

// GetRule 取一条媒体差价规则;无则返回 nil,nil。
func (s *Service) GetRule(scope string, scopeID int64, target string) (*PricingRule, error) {
	var r PricingRule
	err := s.db.Where("scope = ? AND scope_id = ? AND target = ?", scope, scopeID, target).First(&r).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &r, nil
}

// ListRules 列出某 scope 的全部规则。
func (s *Service) ListRules(scope string, scopeID int64) ([]PricingRule, error) {
	var rows []PricingRule
	err := s.db.Where("scope = ? AND scope_id = ?", scope, scopeID).Find(&rows).Error
	return rows, err
}

// SaveRule upsert 一条媒体差价规则。落库前逐档校验,避免脏数据使 markupFromRule 行为异常。
func (s *Service) SaveRule(scope string, scopeID int64, target string, tiers []Tier) error {
	if err := validateTiers(tiers); err != nil {
		return err
	}
	raw, err := json.Marshal(tiers)
	if err != nil {
		return err
	}
	return s.db.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "scope"}, {Name: "scope_id"}, {Name: "target"}},
		DoUpdates: clause.AssignmentColumns([]string{"tiers_json", "updated_at"}),
	}).Create(&PricingRule{Scope: scope, ScopeID: scopeID, Target: target, TiersJSON: raw}).Error
}

// ── 解析 ────────────────────────────────────────────────────────────────────

func (s *Service) parentAgentID(tenantID int64) int64 {
	var row struct{ ParentAgentID int64 }
	s.db.Table("organizations").Select("parent_agent_id").Where("id = ?", tenantID).Scan(&row)
	return row.ParentAgentID
}

// ResolveCreditConsume 解析某租户某动作的算力值消耗量与三方分账。
func (s *Service) ResolveCreditConsume(tenantID int64, action string) RevenueSplit {
	cost := s.creditAmount(action, LevelCost, 0)
	parent := s.parentAgentID(tenantID)

	var consume, superCr, agentCr, agentTenant int64
	if parent == 0 {
		consume = s.creditAmount(action, LevelDirect, 0)
		superCr = consume - cost
	} else {
		agentTier := s.agentCreditAmount(action, parent)
		consume = s.creditAmount(action, LevelAgentCustomer, parent)
		if consume == 0 {
			consume = agentTier // 代理未设档 → 按代理进货档,代理赚 0
		}
		// 夹逼有效进货档到 [cost, consume]:保证 成本+超管+代理 = consume 恒等,
		// 即便单代理被错配成进货档 > 客户价,也不会把超管利润记成超过实收(不串账)。
		eff := min(max(agentTier, cost), consume)
		superCr = eff - cost
		agentCr = consume - eff
		agentTenant = parent
	}
	if superCr < 0 {
		superCr = 0
	}
	if agentCr < 0 {
		agentCr = 0
	}
	// 分项折算成"分"用于 revenue_shares 记账/展示。为保证报表自洽
	// (平台成本 + 超管利润 + 代理分润 恒等于 gross),先算 gross / 成本 / 代理分润,
	// 再让超管利润吸收亚分级舍入尾差。唯一真实资金动作是代理分润入账(取 agentProfit),
	// 退款按存量反向冲销,故此调整不影响真实付款,仅让报表三项之和精确等于 gross。
	gross := s.credit.CreditsToCents(consume)
	platformCost := s.credit.CreditsToCents(cost)
	agentProfit := s.credit.CreditsToCents(agentCr)
	superProfit := max(gross-platformCost-agentProfit, 0)
	return RevenueSplit{
		GrossCents:        gross,
		GrossCredits:      consume,
		PlatformCostCents: platformCost,
		SuperProfitCents:  superProfit,
		AgentProfitCents:  agentProfit,
		AgentTenantID:     agentTenant,
	}
}

// markup 按底价区间命中阶梯,算出加价(分)。
func (s *Service) markup(scope string, scopeID int64, target string, baseCents int64) int64 {
	r, err := s.GetRule(scope, scopeID, target)
	if err != nil || r == nil {
		return 0
	}
	return markupFromRule(r, baseCents)
}

// markupFromRule 在已取到的规则上按底价命中阶梯算加价(分)。
func markupFromRule(r *PricingRule, baseCents int64) int64 {
	for _, t := range r.Tiers() {
		if baseCents >= t.MinCents && (t.MaxCents == 0 || baseCents < t.MaxCents) {
			if t.Type == TierPercent {
				return baseCents * t.Value / 100
			}
			return t.Value // fixed:分
		}
	}
	return 0
}

// validateTiers 校验媒体差价阶梯的基本合法性,拦截脏数据(负值/区间倒置/未知类型)。
// 注:percent 加价可超过 100(如 +130%),故不限制百分比上界。
func validateTiers(tiers []Tier) error {
	for i, t := range tiers {
		n := i + 1
		if t.Type != TierFixed && t.Type != TierPercent {
			return fmt.Errorf("第 %d 档加价方式无效(仅 固定/百分比)", n)
		}
		if t.MinCents < 0 {
			return fmt.Errorf("第 %d 档区间下限不能为负", n)
		}
		if t.Value < 0 {
			return fmt.Errorf("第 %d 档加价值不能为负", n)
		}
		if t.MaxCents != 0 && t.MaxCents <= t.MinCents {
			return fmt.Errorf("第 %d 档区间上限须为 0(不限)或大于下限", n)
		}
	}
	return nil
}

// agentMarkup 媒体「超管→代理」进货加价(分):优先该代理的单独配置
// (scope=platform, scope_id=agentID, target=agent),无则回落全局(scope_id=0)。
func (s *Service) agentMarkup(agentID, baseCents int64) int64 {
	if agentID > 0 {
		if r, _ := s.GetRule(ScopePlatform, agentID, LevelAgent); r != nil && len(r.Tiers()) > 0 {
			return markupFromRule(r, baseCents)
		}
	}
	return s.markup(ScopePlatform, 0, LevelAgent, baseCents)
}

// agentCreditAmount 算力「代理进货档」每次消耗量:优先该代理的单独配置
// (level=agent, scope_id=agentID),无则回落全局(scope_id=0)。
func (s *Service) agentCreditAmount(action string, agentID int64) int64 {
	if agentID > 0 {
		if v := s.creditAmount(action, LevelAgent, agentID); v > 0 {
			return v
		}
	}
	return s.creditAmount(action, LevelAgent, 0)
}

// ResolveMediaPrice 解析媒体广场发文的最终价(分)与三方分账。baseCents 为媒体底价(分)。
func (s *Service) ResolveMediaPrice(tenantID, baseCents int64) RevenueSplit {
	parent := s.parentAgentID(tenantID)
	if parent == 0 {
		mk := s.markup(ScopePlatform, 0, LevelDirect, baseCents)
		return RevenueSplit{
			GrossCents:        baseCents + mk,
			PlatformCostCents: baseCents,
			SuperProfitCents:  mk,
		}
	}
	agentMk := s.agentMarkup(parent, baseCents)
	agentCost := baseCents + agentMk
	custMk := s.markup(ScopeAgent, parent, LevelAgentCustomer, agentCost) // 逐级累加:基数=代理进货价
	return RevenueSplit{
		GrossCents:        agentCost + custMk,
		PlatformCostCents: baseCents,
		SuperProfitCents:  agentMk,
		AgentProfitCents:  custMk,
		AgentTenantID:     parent,
	}
}

// MediaPriceMatrix 某媒体底价对应的「不同角色价」(均为分),供超管资源价目表展示。
type MediaPriceMatrix struct {
	CostCents           int64 `json:"cost_cents"`            // 平台成本价(=上游底价)
	DirectCents         int64 `json:"direct_cents"`          // 直客价(底价 + 平台直客加价)
	AgentWholesaleCents int64 `json:"agent_wholesale_cents"` // 代理进货价(底价 + 平台代理加价,全局默认)
}

// MediaPriceMatrix 用全局差价规则(scope=platform, scope_id=0)算出三档角色价。
// 不针对具体代理——代理对其客户的加价由各代理自行配置,此处只给"平台级"统一口径。
func (s *Service) MediaPriceMatrix(baseCents int64) MediaPriceMatrix {
	if baseCents < 0 {
		baseCents = 0
	}
	return MediaPriceMatrix{
		CostCents:           baseCents,
		DirectCents:         baseCents + s.markup(ScopePlatform, 0, LevelDirect, baseCents),
		AgentWholesaleCents: baseCents + s.markup(ScopePlatform, 0, LevelAgent, baseCents),
	}
}

// AgentMediaPriceView 中心代理视角的媒体价目:给定资源底价,返回
//   - wholesaleCents:该代理的进货价(成本)= 底价 + 平台对该代理的进货加价
//   - customerCents :该代理对其客户的报价 = 进货价 + 代理对客户加价(ScopeAgent/LevelAgentCustomer)
//
// 供 agent-web「媒体价目」页按代理维度展示「成本价 / 客户价」两列(不暴露平台底价/直客价口径)。
func (s *Service) AgentMediaPriceView(agentID, baseCents int64) (wholesaleCents, customerCents int64) {
	if baseCents < 0 {
		baseCents = 0
	}
	wholesaleCents = s.ResolveNodeMediaPrice(agentID, baseCents).GrossCents
	customerCents = wholesaleCents + s.markup(ScopeAgent, agentID, LevelAgentCustomer, wholesaleCents)
	return
}

// NodeMediaCustomerCents 节点模式下的客户价:在「中心已下发的进货价(批发价)」基础上叠加本节点代理对客户的加价。
//
// 节点本地只有唯一一个代理(自己),其 agent_customer 媒体差价规则唯一(scope=agent, target=agent_customer,
// 由 ImportForNode 从中心同步),故直接取该规则计算加价,无需先取 nodeAgentID。未配置加价 → 客户价=进货价。
// 注意:入参 wholesaleCents 必须是节点从资源接口拿到的「已合并进货价」,绝不要再走 ScopePlatform 加价(节点无该规则)。
func (s *Service) NodeMediaCustomerCents(wholesaleCents int64) int64 {
	if wholesaleCents < 0 {
		wholesaleCents = 0
	}
	var rule PricingRule
	if err := s.db.Where("scope = ? AND target = ?", ScopeAgent, LevelAgentCustomer).
		Order("scope_id DESC").First(&rule).Error; err == nil {
		return wholesaleCents + markupFromRule(&rule, wholesaleCents)
	}
	return wholesaleCents
}

// CheckCreditEnough 生成前预检:返回需消耗的算力值 + 是否充足。
func (s *Service) CheckCreditEnough(tenantID int64, action string) (int64, bool) {
	split := s.ResolveCreditConsume(tenantID, action) // 客户应付价(含代理对客户加价 custMk)
	if s.nodeMode {
		// 节点(预付费模型):客户本地算力即"代理已充值"(充值时已扣代理中心额度并入预扣池)的额度,
		// 本地够即可生成;中心预扣池核销在 serve-time/消费时把关(池 = Σ各客户本地余额 ≥ 单客户本地,
		// 不会误拒)。【不再预检代理中心算力】——代理额度已在充值时前置消耗,中心算力可能为 0(全转入
		// 预扣池),旧的 acct.Credits>0 门槛会把"已给客户充够值"的正常生成一律误拒。
		//
		// 仍先拦【取不到客户应付价】(GrossCredits<=0:客户未锚定代理 / 定价档未同步到节点):没本地价
		// 就不该放行(否则 0 价跳过本地扣费、却仍核销预扣池 → 账不平)。
		if split.GrossCredits <= 0 {
			return split.GrossCredits, false
		}
		bal, _ := s.credit.Get(tenantID)
		return split.GrossCredits, bal >= split.GrossCredits
	}
	bal, _ := s.credit.Get(tenantID)
	return split.GrossCredits, bal >= split.GrossCredits
}

// CheckCreditEnoughN 多档计费预检:返回【单档】应付算力 + 余额是否够付 n 档。
//
// 文章按最终 Markdown 每 5000 非空白字符一档计费,故按「单档价 × 档数」预检。
// n<=1 等价 CheckCreditEnough;与其同口径(节点取不到客户应付价 GrossCredits<=0 时不放行)。
func (s *Service) CheckCreditEnoughN(tenantID int64, action string, n int) (int64, bool) {
	if n < 1 {
		n = 1
	}
	split := s.ResolveCreditConsume(tenantID, action)
	if s.nodeMode && split.GrossCredits <= 0 {
		return split.GrossCredits, false
	}
	bal, _ := s.credit.Get(tenantID)
	return split.GrossCredits, bal >= split.GrossCredits*int64(n)
}

// ── 扣费 + 分账(原子,事务内) ───────────────────────────────────────────────

// ChargeCreditConsumeTx 扣算力值 + 写分账 + 代理收益入账(同事务)。
func (s *Service) ChargeCreditConsumeTx(tx *gorm.DB, tenantID int64, action, refType string, refID, operatorID int64) (RevenueSplit, error) {
	split := s.ResolveCreditConsume(tenantID, action)
	// 图片标注是独立动作:独立分账事件 + 独立 credit 流水 biz(consume_image_annotate),与文章/图片生成并列。
	event := creditConsumeEvent(action)
	bizCredit := creditConsumeBiz(action)
	if split.GrossCredits > 0 {
		if _, err := s.credit.DeductTx(tx, credit.TxnInput{
			TenantID: tenantID, Credits: split.GrossCredits, BizType: bizCredit,
			RefType: refType, RefID: refID, OperatorID: operatorID,
			Memo: fmt.Sprintf("%s 生成扣费", action),
		}); err != nil {
			return split, err
		}
	}
	if err := s.settleTx(tx, event, refType, refID, tenantID, split); err != nil {
		return split, err
	}
	return split, nil
}

// ChargeCreditConsumeOnce 以 (refType,refID) 为幂等键收敛单次文章生成扣费。
// 中心模式在同一事务内先锁定首条流水再复检有效分账，避免 worker 崩溃重放造成双扣；
// 节点模式沿用 ChargeCreditConsume 内部 nodeChargeAlreadySettled 守卫。
func (s *Service) ChargeCreditConsumeOnce(tenantID int64, action, refType string, refID, operatorID int64) error {
	if s.nodeMode {
		_, err := s.ChargeCreditConsume(tenantID, action, refType, refID, operatorID)
		return err
	}
	return s.db.Transaction(func(tx *gorm.DB) error {
		// 锁该 ref 已有流水；空集由站群 item 单租约/CAS 串行，已有集在此阻塞到前事务提交。
		var lockRow RevenueShare
		err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("ref_type = ? AND ref_id = ?", refType, refID).Order("id ASC").Take(&lockRow).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		settled, err := nodeChargeAlreadySettled(tx, refType, refID)
		if err != nil || settled {
			return err
		}
		_, err = s.ChargeCreditConsumeTx(tx, tenantID, action, refType, refID, operatorID)
		return err
	})
}

// ChargeMediaPublishTx 扣余额 + 写分账 + 代理收益入账(同事务)。baseCents 为媒体底价。
func (s *Service) ChargeMediaPublishTx(tx *gorm.DB, tenantID, baseCents int64, refType string, refID, operatorID int64) (RevenueSplit, error) {
	if s.nodeMode {
		// 节点 tx 版兜底(主路径走事务外 ChargeMediaPublishNode);无 resource_id/零售价,retailCents=0 → 中心回落重算。
		if err := s.fed.PublishMedia(0, 0, 0, baseCents, 0, refID); err != nil {
			return RevenueSplit{}, err
		}
		return RevenueSplit{}, nil
	}
	split := s.ResolveMediaPrice(tenantID, baseCents)
	if _, err := s.wallet.DeductTx(tx, wallet.TxnInput{
		TenantID: tenantID, Cents: split.GrossCents, BizType: wallet.BizMediaPublish,
		RefType: refType, RefID: refID, OperatorID: operatorID, Memo: "媒体广场发文扣费",
	}); err != nil {
		return split, err
	}
	if err := s.settleTx(tx, EventMediaPublish, refType, refID, tenantID, split); err != nil {
		return split, err
	}
	return split, nil
}

// settleTx 写分账明细 + 代理收益入代理 wallet(同事务)。
func (s *Service) settleTx(tx *gorm.DB, event, refType string, refID, payer int64, sp RevenueSplit) error {
	rs := &RevenueShare{
		EventType: event, RefType: refType, RefID: refID,
		PayerTenantID: payer, AgentTenantID: sp.AgentTenantID,
		GrossCents: sp.GrossCents, GrossCredits: sp.GrossCredits,
		PlatformCostCents: sp.PlatformCostCents, SuperProfitCents: sp.SuperProfitCents,
		AgentProfitCents: sp.AgentProfitCents,
	}
	if err := tx.Create(rs).Error; err != nil {
		return err
	}
	if sp.AgentProfitCents > 0 && sp.AgentTenantID > 0 {
		if _, err := s.wallet.DepositTx(tx, wallet.TxnInput{
			TenantID: sp.AgentTenantID, Cents: sp.AgentProfitCents, BizType: wallet.BizAgentEarning,
			RefType: refType, RefID: refID, Memo: "差价分账收益",
		}); err != nil {
			return err
		}
	}
	return nil
}

// ChargeMediaPublish 自带事务版。
func (s *Service) ChargeMediaPublish(tenantID, baseCents int64, refType string, refID, operatorID int64) (RevenueSplit, error) {
	var sp RevenueSplit
	err := s.db.Transaction(func(tx *gorm.DB) error {
		var e error
		sp, e = s.ChargeMediaPublishTx(tx, tenantID, baseCents, refType, refID, operatorID)
		return e
	})
	return sp, err
}

// creditConsumeEvent 决定算力消费写入 revenue_shares 的分账事件类型,按动作映射。
// 图片标注(ActionImageAnnotate)是与文章/图片生成并列的独立动作,故有独立事件 EventCreditImageAnnotate,
// 分账对账据此单列「图片标注」。退款行由 refundLocalByRef/RefundNodeConsume 读原事件 +"_refund" 自动镜像。
func creditConsumeEvent(action string) string {
	switch action {
	case ActionImage:
		return EventCreditImage
	case ActionImageAnnotate:
		return EventCreditImageAnnotate
	case ActionMetric:
		return EventCreditMetric
	default:
		return EventCreditArticle
	}
}

// creditConsumeBiz 决定客户算力流水(credit_transactions)的 biz_type,按动作映射(图片标注独立 biz)。
func creditConsumeBiz(action string) string {
	switch action {
	case ActionImage:
		return credit.BizConsumeImage
	case ActionImageAnnotate:
		return credit.BizConsumeImageAnnotate
	case ActionMetric:
		return credit.BizConsumeMetric
	default:
		return credit.BizConsumeArticle
	}
}

// ChargeCreditConsume 自带事务版(文章/图片生成扣算力值 + 分账)。
func (s *Service) ChargeCreditConsume(tenantID int64, action, refType string, refID, operatorID int64) (RevenueSplit, error) {
	if s.nodeMode {
		// 节点 saga:① 扣客户本地算力(含代理加价)+ 记本地分账(代理收益);② 回中心扣代理批发;
		// ③ 中心失败则冲销①。客户应付按 ResolveCreditConsume(含加价);中心按 action 批发(不可伪报)。
		// ⚠️ 钱流核心,须联调验证。
		split := s.ResolveCreditConsume(tenantID, action)
		// 节点利润会计:成本以【代理批发(LevelAgent,已同步)】为准,利润=客户应付−批发
		// (节点不下发平台成本 LevelCost,故不能用中心口径的 cost)。
		agentID := s.parentAgentID(tenantID)
		split.PlatformCostCents = s.credit.CreditsToCents(s.agentCreditAmount(action, agentID))
		split.SuperProfitCents = 0
		split.AgentTenantID = agentID
		if split.AgentProfitCents = split.GrossCents - split.PlatformCostCents; split.AgentProfitCents < 0 {
			split.AgentProfitCents = 0
		}
		if err := s.db.Transaction(func(tx *gorm.DB) error {
			if settled, e := nodeChargeAlreadySettled(tx, refType, refID); e != nil {
				return e
			} else if settled {
				return nil
			}
			event := creditConsumeEvent(action)
			bizCredit := creditConsumeBiz(action)
			if split.GrossCredits > 0 {
				if _, e := s.credit.DeductTx(tx, credit.TxnInput{
					TenantID: tenantID, Credits: split.GrossCredits, BizType: bizCredit,
					RefType: refType, RefID: refID, OperatorID: operatorID, Memo: action + " 生成扣费",
				}); e != nil {
					return e
				}
			}
			return s.settleTx(tx, event, refType, refID, tenantID, split)
		}); err != nil {
			return split, err // 客户本地算力不足
		}
		// 节点回中心扣费透传 action:image_annotate 是独立动作,天然落 node{license}:image_annotate 桶,
		// 与图片生成 node{license}:image 物理隔离(根治撞桶漏分账);image_job 等保持原动作,与 serve-time/退款对齐。
		if err := s.fed.ConsumeCredit(action, refID); err != nil {
			_ = s.RefundByRef(refType, refID)
			return split, err
		}
		return split, nil
	}
	var sp RevenueSplit
	err := s.db.Transaction(func(tx *gorm.DB) error {
		var e error
		sp, e = s.ChargeCreditConsumeTx(tx, tenantID, action, refType, refID, operatorID)
		return e
	})
	return sp, err
}

// ChargeCreditConsumeN 对连续 ref [baseRefID, baseRefID+n) 各扣一次客户算力 + 分账。
//
// 第 i 档用 ref=baseRefID+i；第 1 档与中心 serve-time 预扣同 ref，节点 saga 按
// (refType,refID) 去重不双扣，其余档位正常补扣。n<=1 退化为单档。调用前应已用
// CheckCreditEnoughN 预检 n 档余额，正常路径不应出现中途扣费失败。
func (s *Service) ChargeCreditConsumeN(tenantID int64, action, refType string, baseRefID int64, n int, operatorID int64) error {
	if n < 1 {
		n = 1
	}
	var firstErr error
	for i := 0; i < n; i++ {
		if _, err := s.ChargeCreditConsume(tenantID, action, refType, baseRefID+int64(i), operatorID); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// ── 节点(独立部署)批发计量 ────────────────────────────────────────────────
//
// 节点消耗算力/媒体时回中心计量:中心按「代理进货档(LevelAgent)」向该代理收费,
// 超管赚 进货档−成本;代理对其客户的加价在节点本地实现,不在中心结算代理分润。

// ResolveNodeCreditConsume 节点算力消耗的批发解析(LevelAgent 进货档)。
// 优先该代理的单独进货档(scope_id=agentTenantID),无则回落全局。
func (s *Service) ResolveNodeCreditConsume(agentTenantID int64, action string) RevenueSplit {
	cost := s.creditAmount(action, LevelCost, 0)
	// 未设代理档或低于成本 → 按成本,超管不亏。
	consume := max(s.agentCreditAmount(action, agentTenantID), cost)
	// 超管利润 = gross − 平台成本(减法吸收尾差),保证 成本 + 超管 恒等于 gross。
	gross := s.credit.CreditsToCents(consume)
	platformCost := s.credit.CreditsToCents(cost)
	return RevenueSplit{
		GrossCredits:      consume,
		GrossCents:        gross,
		PlatformCostCents: platformCost,
		SuperProfitCents:  gross - platformCost,
	}
}

// ResolveNodeMediaPrice 节点媒体发文的批发价(底价 + 代理进货档加价)。
// 优先该代理的单独媒体差价(scope_id=agentTenantID),无则回落全局。
func (s *Service) ResolveNodeMediaPrice(agentTenantID, baseCents int64) RevenueSplit {
	agentMk := s.agentMarkup(agentTenantID, baseCents)
	return RevenueSplit{
		GrossCents:        baseCents + agentMk,
		PlatformCostCents: baseCents,
		SuperProfitCents:  agentMk,
	}
}

// nodeChargeAlreadySettled 判断 (refType,refID) 是否已有"未冲销"的节点扣费。
//
// 幂等判据:同一 ref 的 charge 行 gross_*>0、refund 行 gross_*<0(RefundByRef 写反向负额),
// 净额>0 即"扣过且未退"。算力消耗看 gross_credits、媒体发文看 gross_cents,两者任一净额>0 即算已扣
// (只看 gross_cents 在 credit→cents 汇率为 0 时会漏判而双扣)。refType(node%d:{action})+refID
// 是节点跨重试稳定的键,据此去重让 FedClient 的传输层重试安全(重复送达不会双扣);已退款后
// (净额归零)允许再次扣费(对应 StartTask 失败冲销后用户重试同一任务)。
func nodeChargeAlreadySettled(tx *gorm.DB, refType string, refID int64) (bool, error) {
	var agg struct {
		NetCents   int64
		NetCredits int64
	}
	if err := tx.Model(&RevenueShare{}).
		Where("ref_type = ? AND ref_id = ?", refType, refID).
		Select("COALESCE(SUM(gross_cents), 0) AS net_cents, COALESCE(SUM(gross_credits), 0) AS net_credits").
		Scan(&agg).Error; err != nil {
		return false, err
	}
	return agg.NetCents > 0 || agg.NetCredits > 0, nil
}

// ChargeNodeCreditConsume 节点上报算力消耗(预付费模型):从代理预扣池核销【客户零售价】+ 把
// 「零售−批发」差价利润结给代理中心钱包 + 写分账。【不再扣代理中心算力】——代理中心额度只在
// 充值(ReserveNodePrepaid)时扣一次,从根上杜绝"充值扣 + 消费扣"双扣。
// 按 refType+refID 幂等:serve-time 预核销与成功后 consume 同 ref,只核销一次;节点重试不重复核销。
// 预扣池不足返回 ErrInsufficientCredits(handler 回 402:代理需给客户充值 / 代理先充中心)。
func (s *Service) ChargeNodeCreditConsume(agentTenantID int64, action, refType string, refID int64) (RevenueSplit, error) {
	var sp RevenueSplit
	err := s.db.Transaction(func(tx *gorm.DB) error {
		if e := s.ensurePoolRowLockedTx(tx, agentTenantID); e != nil {
			return e // 行锁串行化,防 serve-time 与成功后 consume 同 refID 并发重复核销
		}
		sp = s.resolveNodeConsumeSettle(agentTenantID, action)
		if settled, e := nodeChargeAlreadySettled(tx, refType, refID); e != nil {
			return e
		} else if settled {
			return nil // 已核销过且未冲销:幂等返回
		}
		// 分账事件按动作映射:图片标注 action=image_annotate(独立动作)→ EventCreditImageAnnotate。
		event := creditConsumeEvent(action)
		// 从代理预扣池核销客户零售价(条件 UPDATE 防超核销),不再扣代理中心算力。
		if e := s.deductPoolCreditsTx(tx, agentTenantID, sp.GrossCredits); e != nil {
			return e
		}
		// settleTx 写分账 + 把代理差价利润(sp.AgentProfitCents)结入代理中心钱包(可提现)。
		return s.settleTx(tx, event, refType, refID, agentTenantID, sp)
	})
	return sp, err
}

// resolveNodeConsumeSettle 解析节点客户一次算力消耗的「客户零售价 + 三方分账」,用于预扣池核销:
//
//	GrossCredits = 客户零售价(LevelAgentCustomer,未设则回落批发档);
//	AgentProfit  = 零售 − 批发(结给代理,中心可提现);
//	SuperProfit  = 批发 − 成本(减法吸收折算尾差,保证三项之和 = Gross)。
//
// 与中心模式 ResolveCreditConsume 同口径,差别仅在这里直接用 agentTenantID(节点无 parent 查询)。
func (s *Service) resolveNodeConsumeSettle(agentTenantID int64, action string) RevenueSplit {
	wholesale := s.agentCreditAmount(action, agentTenantID) // LevelAgent 批发档
	cost := s.creditAmount(action, LevelCost, 0)
	retail := s.creditAmount(action, LevelAgentCustomer, agentTenantID)
	if retail == 0 {
		retail = wholesale // 代理未设客户档 → 按批发价,代理赚 0
	}
	eff := min(max(wholesale, cost), retail) // 夹逼:成本 ≤ 有效批发 ≤ 零售,防错配串账
	gross := s.credit.CreditsToCents(retail)
	platformCost := s.credit.CreditsToCents(cost)
	agentProfit := s.credit.CreditsToCents(retail - eff) // eff ≤ retail ⇒ 非负
	superProfit := max(gross-platformCost-agentProfit, 0)
	return RevenueSplit{
		GrossCredits:      retail,
		GrossCents:        gross,
		PlatformCostCents: platformCost,
		SuperProfitCents:  superProfit,
		AgentProfitCents:  agentProfit,
		AgentTenantID:     agentTenantID,
	}
}

// ChargeNodeMediaPublish 节点上报媒体发文(预付费模型):从代理预扣池(余额口径)核销【客户零售价】
// + 把代理对客户加价结给代理中心钱包 + 写分账。【不再扣代理中心余额】——只在充值时扣一次,杜绝双扣。
// 按 refType+refID 幂等。预扣池不足返回 ErrInsufficientBalance(handler 回 402)。
func (s *Service) ChargeNodeMediaPublish(agentTenantID, baseCents, retailCents int64, refType string, refID int64) (RevenueSplit, error) {
	var sp RevenueSplit
	err := s.db.Transaction(func(tx *gorm.DB) error {
		if e := s.ensurePoolRowLockedTx(tx, agentTenantID); e != nil {
			return e // 行锁串行化,防同 refID 并发重复核销
		}
		// 池核销额严格用【节点本地实扣零售价 retailCents】,保证「池扣额==节点本地客户扣额」消除价表漂移期不一致;
		// retailCents<=0(如 tx 版兜底未上报零售价)才回落中心重算。成本仍按中心真实底价(防伪报)。
		if retailCents > 0 {
			sp = s.resolveNodeMediaSettleRetail(agentTenantID, baseCents, retailCents)
		} else {
			sp = s.resolveNodeMediaSettle(agentTenantID, baseCents)
		}
		if settled, e := nodeChargeAlreadySettled(tx, refType, refID); e != nil {
			return e
		} else if settled {
			return nil // 已核销过且未冲销:幂等返回
		}
		// 从代理预扣池(余额口径)核销客户零售价,不再扣代理中心余额。
		if e := s.deductPoolCentsTx(tx, agentTenantID, sp.GrossCents); e != nil {
			return e
		}
		return s.settleTx(tx, EventMediaPublish, refType, refID, agentTenantID, sp)
	})
	return sp, err
}

// resolveNodeMediaSettle 节点媒体发文的「客户零售价 + 分账」:
//
//	零售 = 批发(底价 + 平台对代理加价) + 代理对客户加价;
//	AgentProfit = 代理对客户加价(结给代理);SuperProfit = 平台对代理加价。
func (s *Service) resolveNodeMediaSettle(agentTenantID, baseCents int64) RevenueSplit {
	wholesale := s.ResolveNodeMediaPrice(agentTenantID, baseCents).GrossCents // 底价 + 平台对代理加价
	custMk := s.markup(ScopeAgent, agentTenantID, LevelAgentCustomer, wholesale)
	return RevenueSplit{
		GrossCents:        wholesale + custMk,
		PlatformCostCents: baseCents,
		SuperProfitCents:  wholesale - baseCents,
		AgentProfitCents:  custMk,
		AgentTenantID:     agentTenantID,
	}
}

// resolveNodeMediaSettleRetail 同 resolveNodeMediaSettle,但 Gross(=池核销额)直接用【节点上报的本地实扣零售价】,
// 保证池核销额==节点本地客户实扣额(消除「代理在中心改加价、节点价表未及时同步」漂移期的本地≠池)。成本仍按中心
// 真实底价(防伪报);代理分润吸收"零售−批发",超管利润吸收尾差并夹逼非负,三项之和恒等 Gross(报表自洽)。
// 信任节点上报零售价对资金安全:核销的是【该代理自己预付的池】,客户已被本地余额硬门禁限制,无法越权占用他人额度。
func (s *Service) resolveNodeMediaSettleRetail(agentTenantID, baseCents, retailCents int64) RevenueSplit {
	wholesale := s.ResolveNodeMediaPrice(agentTenantID, baseCents).GrossCents
	agentProfit := retailCents - wholesale
	if agentProfit < 0 {
		agentProfit = 0
	}
	superProfit := retailCents - baseCents - agentProfit
	if superProfit < 0 {
		superProfit = 0
	}
	return RevenueSplit{
		GrossCents:        retailCents,
		PlatformCostCents: baseCents,
		SuperProfitCents:  superProfit,
		AgentProfitCents:  agentProfit,
		AgentTenantID:     agentTenantID,
	}
}

// ── 节点预付费:代理级预扣池(充值入池 / 消费核销 / 退款回池 / 赦免) ───────────────
//
// 设计见 docs/refactor-plan-node-prepaid-recharge.md。核心:节点"代理给客户充值"时 1:1 扣代理中心
// 算力/余额并转入【按代理聚合的预扣池】;客户消费时从预扣池核销(ChargeNodeCredit/MediaConsume),
// 不再二次扣代理 → 代理中心额度全链路只在充值时扣一次,杜绝双扣;且代理无法给客户充超过自己中心
// 额度的钱(硬拒绝、不透支)。每客户硬上限由其节点本地余额把关。

// depositPoolTx 给代理预扣池入账(充值/退款回池/赦免);首次自动建行(upsert),并发安全。
func (s *Service) depositPoolTx(tx *gorm.DB, agentTenantID, credits, cents int64) error {
	if credits < 0 || cents < 0 {
		return errors.New("pricing: 预扣池入账额不能为负")
	}
	if credits == 0 && cents == 0 {
		return nil
	}
	return tx.Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "agent_tenant_id"}},
		DoUpdates: clause.Assignments(map[string]any{
			"pool_credits": gorm.Expr("pool_credits + ?", credits),
			"pool_cents":   gorm.Expr("pool_cents + ?", cents),
			"version":      gorm.Expr("version + 1"),
		}),
	}).Create(&NodePrepaidPool{AgentTenantID: agentTenantID, PoolCredits: credits, PoolCents: cents}).Error
}

// ensurePoolRowLockedTx 确保代理预扣池行存在并对其加行锁(SELECT ... FOR UPDATE),用于串行化同一代理的
// 充值/核销/退款事务。这样后到的事务会阻塞到前一事务提交,其后的 nodeChargeAlreadySettled 普通读才能
// 看到前者已提交的 revenue_share——消除"同 refID 并发各自通过幂等检查 → 重复扣减"的 REPEATABLE READ
// 快照陷阱。首充时本无池行,故先用 OnConflict-DoNothing 幂等建零行再锁(否则 FOR UPDATE 锁不住空行)。
func (s *Service) ensurePoolRowLockedTx(tx *gorm.DB, agentTenantID int64) error {
	if e := tx.Clauses(clause.OnConflict{DoNothing: true}).
		Create(&NodePrepaidPool{AgentTenantID: agentTenantID}).Error; e != nil {
		return e
	}
	var p NodePrepaidPool
	return tx.Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("agent_tenant_id = ?", agentTenantID).First(&p).Error
}

// deductPoolCreditsTx 从代理预扣池核销算力(条件 UPDATE 防超核销);不足返回 ErrInsufficientCredits。
func (s *Service) deductPoolCreditsTx(tx *gorm.DB, agentTenantID, credits int64) error {
	if credits <= 0 {
		return nil
	}
	res := tx.Model(&NodePrepaidPool{}).
		Where("agent_tenant_id = ? AND pool_credits >= ?", agentTenantID, credits).
		Updates(map[string]any{
			"pool_credits": gorm.Expr("pool_credits - ?", credits),
			"version":      gorm.Expr("version + 1"),
		})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return ErrInsufficientCredits
	}
	return nil
}

// deductPoolCentsTx 从代理预扣池核销余额(分,条件 UPDATE 防超核销);不足返回 ErrInsufficientBalance。
func (s *Service) deductPoolCentsTx(tx *gorm.DB, agentTenantID, cents int64) error {
	if cents <= 0 {
		return nil
	}
	res := tx.Model(&NodePrepaidPool{}).
		Where("agent_tenant_id = ? AND pool_cents >= ?", agentTenantID, cents).
		Updates(map[string]any{
			"pool_cents": gorm.Expr("pool_cents - ?", cents),
			"version":    gorm.Expr("version + 1"),
		})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return ErrInsufficientBalance
	}
	return nil
}

// NodeLocalBalanceTotals 汇总节点本地全部企业客户(tenant_id>0)的算力/余额合计(分),供存量一次性赦免上报。
// 仅节点库有意义(节点上租户即企业客户;无代理本地租户)。
func (s *Service) NodeLocalBalanceTotals() (credits, cents int64) {
	s.db.Table("credit_balances").Where("tenant_id > 0").Select("COALESCE(SUM(credits),0)").Scan(&credits)
	s.db.Table("wallet_balances").Where("tenant_id > 0").Select("COALESCE(SUM(balance_cents),0)").Scan(&cents)
	return
}

// HasNodePrepaidActivity 节点是否已发生新预扣池模型的充值/兑换(存在 node_grant_record 或 node_convert_record)。
// 赦免(AmnestySeed)汇总【全部】本地客户余额写入池;若新模型已经灌过池(代理给客户充值 / 客户余额兑算力),
// 这些余额已在池里,再赦免会把已灌部分【重复计入】→ 池翻倍,多出的那份无人付费、由平台兜底。故赦免前必须为假
// (只允许在升级后、任何新模型充值/兑换之前一次性执行)。
func (s *Service) HasNodePrepaidActivity() bool {
	var n int64
	if s.db.Model(&NodeGrantRecord{}).Count(&n); n > 0 {
		return true
	}
	s.db.Model(&NodeConvertRecord{}).Count(&n)
	return n > 0
}

// CheckNodePoolConsistency 节点诊断(只读+告警,不改账):比对【代理预扣池】与【Σ客户本地余额/算力】。
// 不变式 pool==Σ本地 在充值/消费/退款/兑换正确时恒成立;偏离主要来自价表同步窗口内的算力消费——其池核销在
// serve-time 按中心价预扣、客户本地按(可能滞后的)节点价扣,二者短暂不等(媒体路径已上报本地实扣零售价消除)。
// 偏离会被本检查打到日志供运维对账;周期调用(随 30min 同步)。
func (s *Service) CheckNodePoolConsistency(agentTenantID int64) {
	if !s.nodeMode || agentTenantID <= 0 {
		return
	}
	poolCredits, poolCents := s.PoolOf(agentTenantID)
	localCredits, localCents := s.NodeLocalBalanceTotals()
	if poolCredits != localCredits || poolCents != localCents {
		s.log.Warn("node 预扣池一致性偏离(池 != Σ客户本地,多为算力价表同步窗口消费所致,需对账核查)",
			zap.Int64("pool_credits", poolCredits), zap.Int64("local_credits", localCredits),
			zap.Int64("pool_cents", poolCents), zap.Int64("local_cents", localCents))
	}
}

// PoolOf 取某代理预扣池余量(算力/余额分);无池视为 0。供节点 admin 展示「可分配额度」。
func (s *Service) PoolOf(agentTenantID int64) (credits, cents int64) {
	var p NodePrepaidPool
	if err := s.db.Where("agent_tenant_id = ?", agentTenantID).First(&p).Error; err != nil {
		return 0, 0
	}
	return p.PoolCredits, p.PoolCents
}

// ReserveNodePrepaid 中心侧:节点给客户充值时,1:1 扣代理中心算力/余额(硬拒绝、不透支)并转入预扣池。
// 同事务原子:扣代理 + 入池 + 写一行 node_grant_reserve 分账(幂等载体)。代理中心额度不足整笔失败。
// 按 (refType, refID) 幂等:fed 传输层重试不会重复扣代理。
func (s *Service) ReserveNodePrepaid(agentTenantID, credits, cents, operatorID int64, refType string, refID int64) error {
	if agentTenantID <= 0 {
		return errors.New("pricing: 无效的代理")
	}
	if credits < 0 || cents < 0 || (credits == 0 && cents == 0) {
		return errors.New("pricing: 充值额或算力值需为正")
	}
	return s.db.Transaction(func(tx *gorm.DB) error {
		if e := s.ensurePoolRowLockedTx(tx, agentTenantID); e != nil {
			return e // 行锁串行化同一代理,防同 refID 并发重复扣代理
		}
		if settled, e := nodeChargeAlreadySettled(tx, refType, refID); e != nil {
			return e
		} else if settled {
			return nil // 已充过且未撤销:幂等返回,不重复扣代理
		}
		if credits > 0 {
			if _, e := s.credit.DeductTx(tx, credit.TxnInput{
				TenantID: agentTenantID, Credits: credits, BizType: credit.BizGrantOut,
				RefType: "node_grant", RefID: refID, OperatorID: operatorID, Memo: "节点给客户充值·扣代理算力",
			}); e != nil {
				return e // 代理中心算力不足 → 整笔失败(不透支)
			}
		}
		if cents > 0 {
			if _, e := s.wallet.DeductTx(tx, wallet.TxnInput{
				TenantID: agentTenantID, Cents: cents, BizType: wallet.BizGrantOut,
				RefType: "node_grant", RefID: refID, OperatorID: operatorID, Memo: "节点给客户充值·扣代理余额",
			}); e != nil {
				return e // 代理中心余额不足 → 整笔失败(不透支)
			}
		}
		if e := s.depositPoolTx(tx, agentTenantID, credits, cents); e != nil {
			return e
		}
		return tx.Create(&RevenueShare{
			EventType: "node_grant_reserve", RefType: refType, RefID: refID,
			PayerTenantID: agentTenantID, AgentTenantID: agentTenantID,
			GrossCents: cents, GrossCredits: credits,
		}).Error
	})
}

// ReleaseNodePrepaid 中心侧:撤销一次未消费的充值(节点本地入账失败的 saga 回滚 / 代理撤充)。
// 把预扣池扣回 + 退回代理中心额度 + 写反向分账。按 (refType, refID) 幂等(已撤则跳过)。
// 若该笔充值额度已被消费核销(池中余量不足扣回)→ 返回错误(不能退已用额度)。
func (s *Service) ReleaseNodePrepaid(agentTenantID, credits, cents int64, refType string, refID int64) error {
	if agentTenantID <= 0 {
		return errors.New("pricing: 无效的代理")
	}
	return s.db.Transaction(func(tx *gorm.DB) error {
		// 行锁先于幂等 Count(REPEATABLE READ 快照陷阱:并发同 ref 否则可双重冲销),与 ReserveNodePrepaid 对齐。
		if e := s.ensurePoolRowLockedTx(tx, agentTenantID); e != nil {
			return e
		}
		var reversed int64
		if e := tx.Model(&RevenueShare{}).
			Where("ref_type = ? AND ref_id = ? AND event_type = ?", refType, refID, "node_grant_reserve_refund").
			Count(&reversed).Error; e != nil {
			return e
		}
		if reversed > 0 {
			return nil // 已撤销:幂等跳过
		}
		if e := s.deductPoolCreditsTx(tx, agentTenantID, credits); e != nil {
			return e // 池中算力不足 → 该充值额度已被消费,不能撤
		}
		if e := s.deductPoolCentsTx(tx, agentTenantID, cents); e != nil {
			return e
		}
		if credits > 0 {
			if _, e := s.credit.AddTx(tx, credit.TxnInput{
				TenantID: agentTenantID, Credits: credits, BizType: credit.BizRefund,
				RefType: "node_grant", RefID: refID, Memo: "撤销给客户充值·退回代理算力",
			}); e != nil {
				return e
			}
		}
		if cents > 0 {
			if _, e := s.wallet.DepositTx(tx, wallet.TxnInput{
				TenantID: agentTenantID, Cents: cents, BizType: wallet.BizRefund,
				RefType: "node_grant", RefID: refID, Memo: "撤销给客户充值·退回代理余额",
			}); e != nil {
				return e
			}
		}
		return tx.Create(&RevenueShare{
			EventType: "node_grant_reserve_refund", RefType: refType, RefID: refID,
			PayerTenantID: agentTenantID, AgentTenantID: agentTenantID,
			GrossCents: -cents, GrossCredits: -credits,
		}).Error
	})
}

// ReclaimDeletedCustomerToAgent 中心侧:删除节点客户时把其本地剩余余额/算力退回代理。与 ReleaseNodePrepaid 同址
// (扣预扣池 + 退代理中心钱包/算力 + 写反向分账),但有两点差异以适配「删除返还」:
//
//	① 释放额按【池可用余量】夹取 min(请求, 池余量):价表同步窗口内算力消费可能令 pool < Σ客户本地,差额是节点按
//	   滞后价少扣客户的让利(phantom),不该向代理造币补足;夹取后绝不像 ReleaseNodePrepaid 那样池不足即硬失败、
//	   让删除记录永久卡 pending、代理连池本可覆盖的合法部分也收不到。代理拿回池里真有的部分,差额落 warn 待对账。
//	② 代理侧流水写 biz_type=customer_reclaim + memo「删除客户·退回代理」(ReleaseNodePrepaid 的 memo 是
//	   「撤销给客户充值」,语义不符)。流水 ref_type 仍用 node_grant 与既有节点流水同源(目标客户由节点侧解析)。
//
// 按 (refType, refID) 幂等(node_delete_reclaim 反向分账计数);行锁先于幂等 Count,与 Reserve/ReleaseNodePrepaid 对齐。
func (s *Service) ReclaimDeletedCustomerToAgent(agentTenantID, credits, cents int64, refType string, refID int64) error {
	if agentTenantID <= 0 {
		return errors.New("pricing: 无效的代理")
	}
	if credits < 0 || cents < 0 {
		return errors.New("pricing: 返还额不能为负")
	}
	return s.db.Transaction(func(tx *gorm.DB) error {
		if e := s.ensurePoolRowLockedTx(tx, agentTenantID); e != nil {
			return e // 行锁先于幂等 Count(REPEATABLE READ 快照陷阱),与 ReleaseNodePrepaid 对齐
		}
		var done int64
		if e := tx.Model(&RevenueShare{}).
			Where("ref_type = ? AND ref_id = ? AND event_type = ?", refType, refID, "node_delete_reclaim").
			Count(&done).Error; e != nil {
			return e
		}
		if done > 0 {
			return nil // 已退:幂等跳过
		}
		var pool NodePrepaidPool
		if e := tx.Where("agent_tenant_id = ?", agentTenantID).First(&pool).Error; e != nil {
			return e // 池行已被 ensurePoolRowLockedTx 建好,必存在
		}
		relCredits, relCents := credits, cents
		if relCredits > pool.PoolCredits {
			relCredits = pool.PoolCredits
		}
		if relCents > pool.PoolCents {
			relCents = pool.PoolCents
		}
		if relCredits < credits || relCents < cents {
			s.log.Warn("node 删除返还:预扣池不足额(价表同步窗口漂移),按池余量退还,差额为节点让利不向代理补足",
				zap.Int64("agent", agentTenantID), zap.Int64("ref", refID),
				zap.Int64("req_credits", credits), zap.Int64("rel_credits", relCredits),
				zap.Int64("req_cents", cents), zap.Int64("rel_cents", relCents))
		}
		if relCredits > 0 {
			if e := s.deductPoolCreditsTx(tx, agentTenantID, relCredits); e != nil {
				return e
			}
			if _, e := s.credit.AddTx(tx, credit.TxnInput{
				TenantID: agentTenantID, Credits: relCredits, BizType: credit.BizReclaim,
				RefType: "node_grant", RefID: refID, Memo: "删除客户·退回代理算力",
			}); e != nil {
				return e
			}
		}
		if relCents > 0 {
			if e := s.deductPoolCentsTx(tx, agentTenantID, relCents); e != nil {
				return e
			}
			if _, e := s.wallet.DepositTx(tx, wallet.TxnInput{
				TenantID: agentTenantID, Cents: relCents, BizType: wallet.BizReclaim,
				RefType: "node_grant", RefID: refID, Memo: "删除客户·退回代理余额",
			}); e != nil {
				return e
			}
		}
		// 始终写幂等标记(即便 rel 全为 0,如池已空):令 (refType,refID) 终态,reconcile 不再无限重试。
		return tx.Create(&RevenueShare{
			EventType: "node_delete_reclaim", RefType: refType, RefID: refID,
			PayerTenantID: agentTenantID, AgentTenantID: agentTenantID,
			GrossCents: -relCents, GrossCredits: -relCredits,
		}).Error
	})
}

// ConvertNodePoolToCredits 中心侧:节点客户用余额兑算力时,在【代理预扣池】内把 pool_cents 按【中心权威
// 兑换率】(s.credit.CentsToCredits,代理不可改)折成 pool_credits —— 价值守恒、不动代理中心额度,只是
// 把已预扣的额度换个币种,从而维持「池==Σ客户本地」两维不变式(客户本地同步:余额↓X、算力↑Y)。
// 返回折得的算力值 Y。同事务原子 + 按 (refType,refID) 幂等(node_convert 标记;命中则回读首次 Y,池不再二次动)。
func (s *Service) ConvertNodePoolToCredits(agentTenantID, cents int64, refType string, refID int64) (int64, error) {
	if agentTenantID <= 0 || cents <= 0 {
		return 0, errors.New("pricing: 无效的兑换")
	}
	credits := s.credit.CentsToCredits(cents) // 中心权威兑换率(向下取整,不多送)
	if credits <= 0 {
		return 0, errors.New("pricing: 兑换金额过小,不足以兑换 1 算力值")
	}
	err := s.db.Transaction(func(tx *gorm.DB) error {
		if e := s.ensurePoolRowLockedTx(tx, agentTenantID); e != nil {
			return e // 行锁串行化,防同 refID 并发重复折算
		}
		var prior RevenueShare
		e := tx.Where("ref_type = ? AND ref_id = ? AND event_type = ?", refType, refID, "node_convert").
			Order("id DESC").First(&prior).Error
		if e == nil {
			credits = prior.GrossCredits // 幂等命中:回读首次折算的算力值,池不再二次动
			return nil
		}
		if !errors.Is(e, gorm.ErrRecordNotFound) {
			return e
		}
		if e := s.deductPoolCentsTx(tx, agentTenantID, cents); e != nil {
			return e // 池余额不足(理论上客户本地够则池够;防御性返回)
		}
		if e := s.depositPoolTx(tx, agentTenantID, credits, 0); e != nil {
			return e
		}
		// 记一行 node_convert 标记:GrossCents 记池内减少的分(负)、GrossCredits 记增加的算力(正),供幂等回读+审计。
		return tx.Create(&RevenueShare{
			EventType: "node_convert", RefType: refType, RefID: refID,
			PayerTenantID: agentTenantID, AgentTenantID: agentTenantID,
			GrossCents: -cents, GrossCredits: credits,
		}).Error
	})
	return credits, err
}

// RevertNodePoolConvert 撤销一次池内兑换(节点本地入账失败的 saga 回滚):池 pool_credits 扣回 Y、pool_cents 补回 X,
// 写反向 node_convert_refund 标记。按 (refType,refID) 幂等(已撤则跳过)。
func (s *Service) RevertNodePoolConvert(agentTenantID, cents, credits int64, refType string, refID int64) error {
	if agentTenantID <= 0 {
		return errors.New("pricing: 无效的代理")
	}
	return s.db.Transaction(func(tx *gorm.DB) error {
		// 行锁必须先于幂等 Count:REPEATABLE READ 下,若 Count 在加锁前发生,并发同 ref 两事务会各自读到
		// 旧快照(都没看到对方的 refund 行)从而双重冲销。先 FOR UPDATE 串行化,后到者待前者提交再读到 refund 行。
		if e := s.ensurePoolRowLockedTx(tx, agentTenantID); e != nil {
			return e
		}
		var reversed int64
		if e := tx.Model(&RevenueShare{}).
			Where("ref_type = ? AND ref_id = ? AND event_type = ?", refType, refID, "node_convert_refund").
			Count(&reversed).Error; e != nil {
			return e
		}
		if reversed > 0 {
			return nil // 已撤销:幂等跳过
		}
		if e := s.deductPoolCreditsTx(tx, agentTenantID, credits); e != nil {
			return e // 该兑换的算力已被消费,不能撤
		}
		if e := s.depositPoolTx(tx, agentTenantID, 0, cents); e != nil {
			return e
		}
		return tx.Create(&RevenueShare{
			EventType: "node_convert_refund", RefType: refType, RefID: refID,
			PayerTenantID: agentTenantID, AgentTenantID: agentTenantID,
			GrossCents: cents, GrossCredits: -credits,
		}).Error
	})
}

// creditExchangeEnabled 读企业「余额兑换算力」开关(organizations.credit_exchange_enabled)。
// 跨表只读查询;列由迁移 0131 保证存在、默认 1。组织不存在放行;真实 DB 错误向上抛。
func (s *Service) creditExchangeEnabled(tenantID int64) (bool, error) {
	var row struct{ CreditExchangeEnabled int8 }
	// 仅 enterprise 行受此开关约束;agent/platform 行查不到→放行(显式契约)。
	err := s.db.Table("organizations").Select("credit_exchange_enabled").
		Where("id = ? AND org_type = ?", tenantID, "enterprise").Take(&row).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return true, nil
		}
		return false, err
	}
	if row.CreditExchangeEnabled == 0 {
		return false, nil
	}
	// 企业自身开关开 → 再叠加代理/节点级「兑换入口」总闸(迁移0151;node 分支读 node_credit_exchange_off)。
	if s.exchangeGate != nil && !s.exchangeGate(tenantID) {
		return false, nil
	}
	return true, nil
}

// BuyCreditsNode 节点客户用本地余额兑换算力(node 形态):中心权威比例(代理不可改)+ 代理预扣池内
// pool_cents→pool_credits 价值守恒再平衡,客户本地同步「余额↓spendCents、算力↑Y」,维持「池==Σ客户本地」。
// saga:① 本地余额预检(不足直接失败,不触碰中心)→ ② 中心 ConvertCredits(得权威 Y + 池再平衡,按 refID 幂等)
// → ③ 本地原子扣余额+加算力 → ④ 本地失败则撤中心(best-effort 幂等)。返回兑换后算力余量、余额、本次到账算力 Y。
func (s *Service) BuyCreditsNode(customerTenantID, spendCents, operatorID int64, idemKey string) (creditsAfter, balanceAfter, added int64, err error) {
	if !s.nodeMode || s.fed == nil {
		return 0, 0, 0, errors.New("pricing: BuyCreditsNode 仅 node 模式可用")
	}
	if customerTenantID <= 0 || spendCents <= 0 {
		return 0, 0, 0, errors.New("pricing: 兑换金额需为正")
	}
	// 「余额兑换算力」开关门禁(node 形态;复用 credit.ErrExchangeDisabled 让 handler 与中心路径统一识别)。
	if ok, e := s.creditExchangeEnabled(customerTenantID); e != nil {
		return 0, 0, 0, e
	} else if !ok {
		return 0, 0, 0, credit.ErrExchangeDisabled
	}
	idemKey = strings.TrimSpace(idemKey)
	if idemKey == "" {
		return 0, 0, 0, errors.New("pricing: 缺少幂等键")
	}
	have, e := s.wallet.Get(customerTenantID)
	if e != nil {
		return 0, 0, 0, e
	}
	if have < spendCents {
		return 0, 0, 0, ErrInsufficientBalance
	}
	// ① 幂等记录:拿稳定 refID(并发同键由唯一约束兜底)。completed→回读幂等成功;rolled_back→拒绝;pending→续做。
	rec, e := s.ensureConvertRecord(idemKey, customerTenantID, spendCents)
	if e != nil {
		return 0, 0, 0, e
	}
	switch rec.Status {
	case NodeGrantCompleted:
		bal, _ := s.wallet.Get(customerTenantID)
		cr, _ := s.credit.Get(customerTenantID)
		return cr, bal, rec.Credits, nil // 已完成:丢响应/双击重试幂等成功
	case NodeGrantRolledBack:
		return 0, 0, 0, errors.New("pricing: 该笔兑换已失败,请重新发起")
	}
	return s.completeConvert(rec, operatorID)
}

// completeConvert 执行/续做一条 pending 兑换记录(saga 主体,也供启动期对账复用):
// ② 中心折算(幂等,得 Y + 池 cents→credits 再平衡)→ ③ 本地原子「扣余额+加算力+置 completed」(对记录行 FOR UPDATE
// 复检防并发双入)→ ④ 本地失败撤中心池折算 + 置 rolled_back。返回兑换后算力余量、余额、本次到账算力。
func (s *Service) completeConvert(rec *NodeConvertRecord, operatorID int64) (creditsAfter, balanceAfter, added int64, err error) {
	cust := rec.CustomerTenantID
	added, e := s.fed.ConvertCredits(rec.SpendCents, rec.RefID)
	if e != nil {
		return 0, 0, 0, e // record 仍 pending,重试/启动对账复用同 refID 续做
	}
	if added <= 0 {
		return 0, 0, 0, errors.New("pricing: 兑换金额过小,不足以兑换 1 算力值")
	}
	s.db.Model(&NodeConvertRecord{}).Where("id = ?", rec.ID).Update("credits", added) // 落中心折得 Y,供 completed 幂等回读+对账
	e = s.db.Transaction(func(tx *gorm.DB) error {
		var locked NodeConvertRecord
		if le := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", rec.ID).First(&locked).Error; le != nil {
			return le
		}
		if locked.Status == NodeGrantCompleted {
			return nil // 并发/重试已入账:跳过,避免客户被双计
		}
		ba, de := s.wallet.DeductTx(tx, wallet.TxnInput{
			TenantID: cust, Cents: rec.SpendCents, BizType: wallet.BizBuyCredit,
			RefType: "credit_purchase", RefID: rec.RefID, OperatorID: operatorID, Memo: "余额兑换算力·扣余额",
		})
		if de != nil {
			return de
		}
		balanceAfter = ba
		ca, ae := s.credit.AddTx(tx, credit.TxnInput{
			TenantID: cust, Credits: added, BizType: credit.BizBuy,
			RefType: "credit_purchase", RefID: rec.RefID, OperatorID: operatorID, Memo: "余额兑换算力·算力入账",
		})
		if ae != nil {
			return ae
		}
		creditsAfter = ca
		return tx.Model(&NodeConvertRecord{}).Where("id = ?", rec.ID).Update("status", NodeGrantCompleted).Error
	})
	if e != nil {
		// ④ 本地入账失败(如重试时余额已被花掉)→ 撤中心池折算 + 标 rolled_back(best-effort,fed 幂等)。
		if re := s.fed.ConvertRefund(rec.SpendCents, added, rec.RefID); re != nil {
			s.log.Error("node convert saga: 本地入账失败且中心撤销失败(需人工对账)",
				zap.Int64("customer", cust), zap.Int64("ref", rec.RefID), zap.Error(re))
		} else {
			s.db.Model(&NodeConvertRecord{}).Where("id = ?", rec.ID).Update("status", NodeGrantRolledBack)
		}
		return 0, 0, 0, e
	}
	return creditsAfter, balanceAfter, added, nil
}

// ensureConvertRecord 幂等记录:存在则校验参数一致后返回;不存在则建 pending 拿稳定 refID(并发同键唯一约束兜底)。
func (s *Service) ensureConvertRecord(idemKey string, customerTenantID, spendCents int64) (*NodeConvertRecord, error) {
	var rec NodeConvertRecord
	err := s.db.Where("idem_key = ?", idemKey).First(&rec).Error
	if err == nil {
		if rec.CustomerTenantID != customerTenantID || rec.SpendCents != spendCents {
			return nil, errors.New("pricing: 幂等键与原兑换参数不一致,请重新发起")
		}
		return &rec, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	refID := NewBillRefID()
	if refID <= 0 {
		return nil, errors.New("pricing: 生成兑换流水号失败,请重试")
	}
	rec = NodeConvertRecord{
		IdemKey: idemKey, CustomerTenantID: customerTenantID, RefID: refID,
		SpendCents: spendCents, Status: NodeGrantPending,
	}
	if e := s.db.Create(&rec).Error; e != nil {
		var existing NodeConvertRecord
		if re := s.db.Where("idem_key = ?", idemKey).First(&existing).Error; re == nil {
			if existing.CustomerTenantID != customerTenantID || existing.SpendCents != spendCents {
				return nil, errors.New("pricing: 幂等键与原兑换参数不一致,请重新发起")
			}
			return &existing, nil
		}
		return nil, e
	}
	return &rec, nil
}

// ReconcilePendingConverts 节点启动期对账:把残留 pending 的兑换记录续做或回滚(消除「中心已折算但本地未提交」
// 的崩溃漂移)。completeConvert 内 fed.ConvertCredits 按 refID 幂等(已折算返回同 Y、池不二次动),本地余额不足则撤中心。
func (s *Service) ReconcilePendingConverts() {
	if !s.nodeMode || s.fed == nil {
		return
	}
	var pend []NodeConvertRecord
	if err := s.db.Where("status = ?", NodeGrantPending).Find(&pend).Error; err != nil {
		s.log.Warn("node convert reconcile: 加载 pending 失败", zap.Error(err))
		return
	}
	for i := range pend {
		rec := pend[i]
		if _, _, _, err := s.completeConvert(&rec, 0); err != nil {
			s.log.Warn("node convert reconcile: 续做失败(下次启动/重试再试)",
				zap.Int64("ref", rec.RefID), zap.Error(err))
		} else {
			s.log.Info("node convert reconcile: pending 兑换已续做完成", zap.Int64("ref", rec.RefID))
		}
	}
}

// RefundNodeConsume 中心侧:节点客户生成失败/发文驳回时,把一次消费核销冲销——核销额回退预扣池 +
// 回收已结给代理的差价利润 + 写反向分账。与 ChargeNodeCredit/MediaConsume 对偶。按 ref 幂等。
// (与中心模式 refundLocalByRef 的区别:这里退回的是【预扣池】而非代理可提现余额,防额度逃逸套现。)
func (s *Service) RefundNodeConsume(refType string, refID int64) error {
	// 并发退款根治(与 refundLocalByRef 同范式):锁行、判已退、动账、写反向行同一事务。
	// 旧实现在事务外先查"是否退过"再开事务加钱,并发请求都看到"尚未退款" → 同一笔重复返还。
	return s.db.Transaction(func(tx *gorm.DB) error {
		var rows []RevenueShare
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("ref_type = ? AND ref_id = ?", refType, refID).
			Order("id DESC").Find(&rows).Error; err != nil {
			return err
		}
		var rs RevenueShare
		found, refunded := false, false
		for _, r := range rows {
			if r.GrossCredits < 0 || r.GrossCents < 0 {
				refunded = true // 已有反向行:已退
				continue
			}
			if !found { // rows 按 id DESC,首个非负行即最近一次核销
				rs, found = r, true
			}
		}
		if !found {
			return nil // 没核销过,无需退
		}
		if refunded {
			return nil // 已退:幂等跳过
		}
		// 1. 核销额回退预扣池(算力消费看 gross_credits;媒体看 gross_cents)。
		if rs.GrossCredits > 0 {
			if e := s.depositPoolTx(tx, rs.AgentTenantID, rs.GrossCredits, 0); e != nil {
				return e
			}
		} else if rs.GrossCents > 0 {
			if e := s.depositPoolTx(tx, rs.AgentTenantID, 0, rs.GrossCents); e != nil {
				return e
			}
		}
		// 2. 回收已结给代理的差价利润(尽力:代理余额不足记 warn 不阻断退款)。
		if rs.AgentProfitCents > 0 && rs.AgentTenantID > 0 {
			if _, e := s.wallet.DeductTx(tx, wallet.TxnInput{
				TenantID: rs.AgentTenantID, Cents: rs.AgentProfitCents, BizType: wallet.BizRefund,
				RefType: refType, RefID: refID, Memo: "退款冲销节点分账收益",
			}); e != nil {
				s.log.Warn("refund node consume: claw back agent earning failed",
					zap.Int64("agent", rs.AgentTenantID), zap.Int64("amount", rs.AgentProfitCents), zap.Error(e))
			}
		}
		// 3. 反向分账明细(负额,标记已退)。
		return tx.Create(&RevenueShare{
			EventType: rs.EventType + "_refund", RefType: refType, RefID: refID,
			PayerTenantID: rs.PayerTenantID, AgentTenantID: rs.AgentTenantID,
			GrossCents: -rs.GrossCents, GrossCredits: -rs.GrossCredits,
			PlatformCostCents: -rs.PlatformCostCents, SuperProfitCents: -rs.SuperProfitCents,
			AgentProfitCents: -rs.AgentProfitCents,
		}).Error
	})
}

// AmnestySeedPool 中心侧:一次性赦免——把节点存量本地客户余额写入预扣池而【不补扣代理】(平台认历史)。
// 按 license 幂等(node_amnesty_seed 唯一)。节点升级首启时调用一次,使存量客户既有余额可继续消费。
func (s *Service) AmnestySeedPool(licenseID, agentTenantID, credits, cents int64) error {
	if licenseID <= 0 || agentTenantID <= 0 {
		return errors.New("pricing: 赦免参数无效")
	}
	return s.db.Transaction(func(tx *gorm.DB) error {
		var existing int64
		if e := tx.Model(&NodeAmnestySeed{}).Where("license_id = ?", licenseID).Count(&existing).Error; e != nil {
			return e
		}
		if existing > 0 {
			return nil // 已赦免:幂等跳过
		}
		if credits > 0 || cents > 0 {
			if e := s.depositPoolTx(tx, agentTenantID, credits, cents); e != nil {
				return e
			}
		}
		return tx.Create(&NodeAmnestySeed{
			LicenseID: licenseID, AgentTenantID: agentTenantID, Credits: credits, Cents: cents,
		}).Error
	})
}

// NodeGrantToCustomer 节点侧 saga:节点运营者(代理)给本地企业客户充值。幂等键 idemKey 由客户端在每次
// 充值意图(打开弹窗)时生成一次、跨重试复用,使"丢响应后用户重试"复用同一 refID(中心按 ref 幂等),
// 不会用新 refID 把代理重复扣费。
//
//	① 落本地 node_grant_record(idemKey 唯一)拿稳定 refID;
//	② 回中心 ReserveNodePrepaid:1:1 扣代理中心额度 + 入预扣池(硬拒绝、不透支),中心按 refID 幂等;
//	③ 中心成功后,本地入客户账 + 同事务标记 record=completed(原子:入账⟺完成);
//	④ 本地入账失败 → 回中心 ReleaseNodePrepaid 撤销② + record=rolled_back,杜绝"代理被扣、客户没到账"。
//
// 重试语义:completed→直接幂等成功;pending→复用 refID 续做;rolled_back→拒绝(提示重新发起)。
// 仅 node 模式可用。customerTenantID 须为本节点【未迁出】的企业客户。
func (s *Service) NodeGrantToCustomer(customerTenantID, balanceCents, credits, operatorID int64, idemKey string) error {
	if !s.nodeMode || s.fed == nil {
		return errors.New("pricing: NodeGrantToCustomer 仅 node 模式可用")
	}
	if customerTenantID <= 0 {
		return errors.New("pricing: 无效的客户")
	}
	if balanceCents < 0 || credits < 0 || (balanceCents == 0 && credits == 0) {
		return errors.New("pricing: 充值金额或算力值需为正")
	}
	idemKey = strings.TrimSpace(idemKey)
	if idemKey == "" {
		return errors.New("pricing: 缺少幂等键")
	}
	// 归属护栏:必须是本地【企业】客户、已锚定代理(parent_agent_id>0)、未迁出。防越权给非本节点客户/
	// 平台(id=0)/已迁出企业充值——service 层最后防线,即便上游漏校验也兜住。
	var org struct {
		OrgType         string
		ParentAgentID   int64
		MigrationStatus string
	}
	if err := s.db.Table("organizations").
		Select("org_type", "parent_agent_id", "migration_status").
		Where("id = ?", customerTenantID).Scan(&org).Error; err != nil {
		return err
	}
	if org.OrgType != "enterprise" {
		return errors.New("pricing: 只能给企业客户充值")
	}
	if org.ParentAgentID == 0 {
		return errors.New("pricing: 该客户未归属任何代理,不能充值")
	}
	if org.MigrationStatus == "migrated" {
		return errors.New("pricing: 该企业已迁出,无法充值")
	}

	// ① 幂等记录:存在则按状态分流;不存在则建 pending 拿稳定 refID(并发同键由唯一约束兜底)。
	rec, err := s.ensureGrantRecord(idemKey, customerTenantID, balanceCents, credits)
	if err != nil {
		return err
	}
	switch rec.Status {
	case NodeGrantCompleted:
		return nil // 已完成:幂等成功
	case NodeGrantRolledBack:
		return errors.New("pricing: 该笔充值已失败,请重新发起")
	}
	refID := rec.RefID

	// ② 回中心扣代理 + 入预扣池(硬拒绝;中心按 refID 幂等,重试不双扣)。
	if err := s.fed.AllocateToCustomer(credits, balanceCents, refID); err != nil {
		return err // record 仍 pending,重试复用同 refID 续做
	}
	// ③ 本地入客户账 + 标记完成(同事务原子:completed ⟺ 已入账,重试不双入)。
	localErr := s.db.Transaction(func(tx *gorm.DB) error {
		// 对记录加行锁 + 复检状态:并发同 idemKey(双击)与重试只入账一次(中心 FOR UPDATE 已保证只扣一次)。
		var locked NodeGrantRecord
		if e := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", rec.ID).First(&locked).Error; e != nil {
			return e
		}
		if locked.Status == NodeGrantCompleted {
			return nil // 并发/重试已入账:跳过,避免客户被双计
		}
		if balanceCents > 0 {
			if _, e := s.wallet.DepositTx(tx, wallet.TxnInput{
				TenantID: customerTenantID, Cents: balanceCents, BizType: wallet.BizGrantIn,
				RefType: "agent_topup", RefID: refID, OperatorID: operatorID, Memo: "代理充值·余额入账",
			}); e != nil {
				return e
			}
		}
		if credits > 0 {
			if _, e := s.credit.AddTx(tx, credit.TxnInput{
				TenantID: customerTenantID, Credits: credits, BizType: credit.BizGrantIn,
				RefType: "agent_topup", RefID: refID, OperatorID: operatorID, Memo: "代理充值·算力值入账",
			}); e != nil {
				return e
			}
		}
		return tx.Model(&NodeGrantRecord{}).Where("id = ?", rec.ID).
			Update("status", NodeGrantCompleted).Error
	})
	if localErr != nil {
		// ④ 本地入账失败 → 撤销中心预扣(best-effort,fed 幂等)+ 标记 rolled_back。
		if e := s.fed.GrantRefund(credits, balanceCents, refID); e != nil {
			s.log.Error("node grant saga: 本地入账失败且中心撤销失败(需人工对账)",
				zap.Int64("customer", customerTenantID), zap.Int64("ref", refID), zap.Error(e))
		} else {
			s.db.Model(&NodeGrantRecord{}).Where("id = ?", rec.ID).Update("status", NodeGrantRolledBack)
		}
		return localErr
	}
	return nil
}

// NodeSignupGiftSetting 节点侧:取本节点所属代理的「新客自费赠送」设置(经中心,中心为权威)。
// 供节点建客户时决定走自费赠送(NodeGrantToCustomer 扣代理预扣池)还是回落平台赠送。仅 node 模式。
func (s *Service) NodeSignupGiftSetting() (enabled bool, credits int64, err error) {
	if !s.nodeMode || s.fed == nil {
		return false, 0, errors.New("pricing: NodeSignupGiftSetting 仅 node 模式可用")
	}
	info, e := s.fed.SignupGift()
	if e != nil {
		return false, 0, e
	}
	return info.Enabled == 1, info.Credits, nil
}

// ensureGrantRecord 取或建充值幂等记录。已存在:校验参数一致(防同键改额)后返回;不存在:建 pending
// 拿稳定 refID。并发同 idemKey 由唯一约束兜底:Create 撞键则回读已有记录续用同一 refID。
func (s *Service) ensureGrantRecord(idemKey string, customerTenantID, balanceCents, credits int64) (*NodeGrantRecord, error) {
	var rec NodeGrantRecord
	err := s.db.Where("idem_key = ?", idemKey).First(&rec).Error
	if err == nil {
		if rec.CustomerTenantID != customerTenantID || rec.BalanceCents != balanceCents || rec.Credits != credits {
			return nil, errors.New("pricing: 幂等键与原充值参数不一致,请重新发起")
		}
		return &rec, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	refID := NewBillRefID()
	if refID <= 0 {
		return nil, errors.New("pricing: 生成充值流水号失败,请重试")
	}
	rec = NodeGrantRecord{
		IdemKey: idemKey, CustomerTenantID: customerTenantID, RefID: refID,
		BalanceCents: balanceCents, Credits: credits, Status: NodeGrantPending,
	}
	if e := s.db.Create(&rec).Error; e != nil {
		// 并发同键:唯一约束冲突 → 回读已有记录(校验参数一致)续用其 refID。
		var existing NodeGrantRecord
		if re := s.db.Where("idem_key = ?", idemKey).First(&existing).Error; re == nil {
			if existing.CustomerTenantID != customerTenantID || existing.BalanceCents != balanceCents || existing.Credits != credits {
				return nil, errors.New("pricing: 幂等键与原充值参数不一致,请重新发起")
			}
			return &existing, nil
		}
		return nil, e
	}
	return &rec, nil
}

// ── 代理给旗下客户手动充值(从代理钱包划转) ──────────────────────────────────

// AgentGrantToCustomer 代理把自己中心钱包的余额/算力值 1:1 划转给旗下某客户(单一资金池)。
// 仅允许给「挂在该代理名下」的企业客户;代理额度不足则整笔回滚。
func (s *Service) AgentGrantToCustomer(agentTenantID, customerTenantID, balanceCents, credits, operatorID int64) error {
	// 节点模式堵漏(纵深防御):节点上 /agent/* 已被 404 拦截使此路径不可达,这里再从 service 层兜底——
	// 节点给客户充值必须走 NodeGrantToCustomer(扣代理中心额度),禁止本地划转绕过中心额度。
	if s.nodeMode {
		return errors.New("pricing: 节点模式请用「给客户充值」(扣代理中心额度),不支持本地划转")
	}
	if customerTenantID <= 0 || customerTenantID == agentTenantID {
		return errors.New("pricing: 无效的客户")
	}
	if balanceCents < 0 || credits < 0 || (balanceCents == 0 && credits == 0) {
		return errors.New("pricing: 充值金额或算力值需为正")
	}
	if s.parentAgentID(customerTenantID) != agentTenantID {
		return errors.New("pricing: 该客户不属于本代理")
	}
	return s.db.Transaction(func(tx *gorm.DB) error {
		if balanceCents > 0 {
			if _, err := s.wallet.DeductTx(tx, wallet.TxnInput{
				TenantID: agentTenantID, Cents: balanceCents, BizType: wallet.BizGrantOut,
				RefType: "agent_topup", RefID: customerTenantID, OperatorID: operatorID, Memo: "给客户充值·扣代理余额",
			}); err != nil {
				return err
			}
			if _, err := s.wallet.DepositTx(tx, wallet.TxnInput{
				TenantID: customerTenantID, Cents: balanceCents, BizType: wallet.BizGrantIn,
				RefType: "agent_topup", RefID: agentTenantID, OperatorID: operatorID, Memo: "代理充值·余额入账",
			}); err != nil {
				return err
			}
		}
		if credits > 0 {
			if _, err := s.credit.DeductTx(tx, credit.TxnInput{
				TenantID: agentTenantID, Credits: credits, BizType: credit.BizGrantOut,
				RefType: "agent_topup", RefID: customerTenantID, OperatorID: operatorID, Memo: "给客户充值·扣代理算力值",
			}); err != nil {
				return err
			}
			if _, err := s.credit.AddTx(tx, credit.TxnInput{
				TenantID: customerTenantID, Credits: credits, BizType: credit.BizGrantIn,
				RefType: "agent_topup", RefID: agentTenantID, OperatorID: operatorID, Memo: "代理充值·算力值入账",
			}); err != nil {
				return err
			}
		}
		return nil
	})
}

// ── 删除客户:把客户「代理注资」的余额/算力返还归属代理 ──────────────────────────
//
// 需求:删除某企业客户时,若客户尚有余额/算力,把其中【代理注资】的部分返还给归属代理(parent_agent_id);
// 客户自充(余额 recharge)、客户自购(算力 buy)、平台来源(signup_gift ref_id=0 / admin_adjust)等【非代理
// 注资】的部分不进代理(留给客户/平台核销)。判据与不变量:
//   - 代理注资来源:余额 = agent_grant_in;算力 = agent_grant_in + 代理自费迎新礼 signup_gift(ref_id>0)。
//     中心赠予(signup_gift ref_id=0)是平台出钱,绝不返还代理;若平台已不再赠送(new_org_gift_credits=0),
//     则无此类流水,该排除项自动为 0,算力即「正常全额返还」。"不同代理不同策略"由 ref_id 自适应:
//     自费代理客户的 signup_gift(ref_id>0)返还,未自费代理客户的 signup_gift(ref_id=0)不返还。
//   - 可替换余额/算力无法溯源消费来源,采【保守口径:代理注资优先被消费】→ 返还 = max(0, 当前 − Σ非代理注资入账)。
//     常见情形(代理包办充值、客户无自充/自购)Σ非代理=0 → 全额返还;客户自充/自购/中心赠予过才会少返。
//   - 仅 org_type='enterprise' 且 parent_agent_id>0 触发;删代理 / 超管直客只软删不返还。
//   - 软删 RowsAffected==1 作幂等闸门:重复 DELETE 不重复返还(软删对已删行命中 0 行)。
//   - 中心模式:代理与客户同库,整笔事务原子(返还失败则不删);节点模式:客户余额/算力在节点本地、代理的钱在
//     中心预扣池,须经 fed 回中心(ReleaseNodePrepaid)→ 走 saga + 启动对账。

// ReclaimAndDeleteTenant 删除企业客户 + 把客户「代理注资」的余额/算力返还归属代理。
// 供删除企业端点(TenantHandler.Delete)调用,替代裸 tenant.Service.Delete —— 后者仍供建号失败回滚(绝不退款)。
func (s *Service) ReclaimAndDeleteTenant(customerTenantID, operatorID int64) error {
	if customerTenantID <= 0 {
		return errors.New("pricing: 无效的客户")
	}
	if s.nodeMode {
		return s.reclaimAndDeleteNode(customerTenantID)
	}
	return s.reclaimAndDeleteCenter(customerTenantID, operatorID)
}

func (s *Service) reclaimAndDeleteCenter(customerTenantID, operatorID int64) error {
	return s.db.Transaction(func(tx *gorm.DB) error {
		var org struct {
			OrgType       string
			ParentAgentID int64
			DisplayName   string
			Name          string
		}
		// 删除前读归属/名(raw Table 不加 deleted_at 过滤);名用于流水 memo 快照(软删后 NamesByIDs 查不到名)。
		tx.Table("organizations").Select("org_type, parent_agent_id, display_name, name").
			Where("id = ?", customerTenantID).Scan(&org)
		// 幂等闸门:只有把 deleted_at 由 NULL 翻成 NOW() 的这一次调用才继续返还。
		res := tx.Exec("UPDATE organizations SET deleted_at = NOW() WHERE id = ? AND deleted_at IS NULL", customerTenantID)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return nil // 已删 / 不存在:幂等 no-op,不重复返还
		}
		if org.OrgType != "enterprise" || org.ParentAgentID <= 0 {
			return nil // 删代理 / 超管直客:仅软删,无归属代理可返还
		}
		// 归属代理校验:必须仍存在、未软删、确为 agent。否则(如先删代理再删其孤儿客户)返还会 upsert 进已软删
		// 代理账户=资金孤儿化;故跳过返还(仅软删客户),落 warn 待人工处置,绝不把钱打进死账户。
		var pa struct{ OrgType string }
		tx.Table("organizations").Select("org_type").
			Where("id = ? AND deleted_at IS NULL", org.ParentAgentID).Scan(&pa)
		if pa.OrgType != "agent" {
			s.log.Warn("删除客户返还:归属代理不存在/已软删/非代理,跳过返还(仅软删客户)",
				zap.Int64("customer", customerTenantID), zap.Int64("parent_agent_id", org.ParentAgentID))
			return nil
		}
		name := org.DisplayName
		if name == "" {
			name = org.Name
		}
		if r := []rune(name); len(r) > 60 {
			name = string(r[:60]) // 防御:截断超长名,避免 memo 超 255 列致整笔退款事务失败
		}
		if err := s.reclaimWalletToAgent(tx, customerTenantID, org.ParentAgentID, operatorID, name); err != nil {
			return err
		}
		return s.reclaimCreditToAgent(tx, customerTenantID, org.ParentAgentID, operatorID, name)
	})
}

// reclaimWalletToAgent 中心模式:把客户「代理注资」的余额(分)转回代理钱包(同事务)。
// 锁客户钱包行(FOR UPDATE)防与在途消费竞态后,按保守口径算可返还额,客户扣减 + 代理入账,均写 customer_reclaim 流水。
func (s *Service) reclaimWalletToAgent(tx *gorm.DB, customerTenantID, agentID, operatorID int64, name string) error {
	var current int64
	var wb wallet.Balance
	switch e := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("tenant_id = ?", customerTenantID).First(&wb).Error; {
	case e == nil:
		current = wb.BalanceCents
	case errors.Is(e, gorm.ErrRecordNotFound):
		return nil // 无钱包行:余额 0,无需返还
	default:
		return e
	}
	if current <= 0 {
		return nil
	}
	// 非代理注资入账(分):客户自充 recharge + 平台调账 admin_adjust(正) + 退款 refund 等,凡 biz_type != agent_grant_in。
	// 【必须当前读】:上面 balance 用 FOR UPDATE 是当前读;若此处用普通聚合(非锁定读),在 REPEATABLE READ 下
	// 会沿用本事务首条一致性读(reclaimAndDeleteCenter 的 org Scan)所钉的旧快照——删除瞬间并发提交的一笔
	// recharge 会被 balance 看到却不被本统计看到 → returnable 多算 → 把客户自充的钱错返给代理。故用 FOR UPDATE
	// 拉取相关流水行(当前读,且持有 balance 行锁后并发入账被挡)在 Go 内求和,使二者可见点一致。
	var deltas []int64
	// 读流水失败(如锁等待超时)必须中止整笔:MySQL 默认 innodb_rollback_on_timeout=OFF 仅回滚该语句、事务继续,
	// 若吞错则 deltas 空→nonAgent=0→returnable=全额→把客户自充也超返给代理,恰好复现本修复要消灭的 bug。
	if e := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
		Table("wallet_transactions").
		Where("tenant_id = ? AND delta_cents > 0 AND biz_type <> ?", customerTenantID, wallet.BizGrantIn).
		Pluck("delta_cents", &deltas).Error; e != nil {
		return e // 回滚=不删不返,可重试
	}
	var nonAgent int64
	for _, d := range deltas {
		nonAgent += d
	}
	returnable := current - nonAgent
	if returnable <= 0 {
		return nil // 当前余额全部来自客户自充/平台来源,无代理注资可返还
	}
	if returnable > current {
		returnable = current // 防御性夹取(口径上不会触发)
	}
	memo := fmt.Sprintf("删除客户「%s」返还余额", name)
	if _, e := s.wallet.DeductTx(tx, wallet.TxnInput{
		TenantID: customerTenantID, Cents: returnable, BizType: wallet.BizReclaim,
		RefType: "customer_reclaim", RefID: customerTenantID, OperatorID: operatorID, Memo: memo,
	}); e != nil {
		return e
	}
	_, e := s.wallet.DepositTx(tx, wallet.TxnInput{
		TenantID: agentID, Cents: returnable, BizType: wallet.BizReclaim,
		RefType: "customer_reclaim", RefID: customerTenantID, OperatorID: operatorID, Memo: memo,
	})
	return e
}

// reclaimCreditToAgent 中心模式:把客户「代理注资」的算力转回代理算力(同事务)。
// 代理注资算力 = agent_grant_in + 代理自费迎新礼 signup_gift(ref_id>0);排除中心赠予(signup_gift ref_id=0)、
// 客户自购(buy)、平台调账(admin_adjust)。保守口径同余额。
func (s *Service) reclaimCreditToAgent(tx *gorm.DB, customerTenantID, agentID, operatorID int64, name string) error {
	var current int64
	var cb credit.Balance
	switch e := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("tenant_id = ?", customerTenantID).First(&cb).Error; {
	case e == nil:
		current = cb.Credits
	case errors.Is(e, gorm.ErrRecordNotFound):
		return nil
	default:
		return e
	}
	if current <= 0 {
		return nil
	}
	// 非代理注资入账(算力):客户自购 buy + 中心赠予 signup_gift(ref_id=0) + 平台调账 admin_adjust(正)等。
	// 代理注资 = agent_grant_in 或 代理自费迎新礼 signup_gift(ref_id>0),二者从非代理统计中排除。
	// 【必须当前读】(理由同 reclaimWalletToAgent):用 FOR UPDATE 拉行在 Go 求和,与 credit 余额的 FOR UPDATE 同可见点,
	// 杜绝 REPEATABLE READ 旧快照下并发 buy/signup_gift 被漏计致超额返还。
	var deltas []int64
	// 读流水失败必须中止整笔(理由同 reclaimWalletToAgent:吞错会致 nonAgent=0→超返)。
	if e := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
		Table("credit_transactions").
		Where("tenant_id = ? AND delta > 0 AND biz_type <> ? AND NOT (biz_type = ? AND ref_id > 0)",
			customerTenantID, credit.BizGrantIn, credit.BizSignupGift).
		Pluck("delta", &deltas).Error; e != nil {
		return e
	}
	var nonAgent int64
	for _, d := range deltas {
		nonAgent += d
	}
	returnable := current - nonAgent
	if returnable <= 0 {
		return nil
	}
	if returnable > current {
		returnable = current
	}
	memo := fmt.Sprintf("删除客户「%s」返还算力", name)
	if _, e := s.credit.DeductTx(tx, credit.TxnInput{
		TenantID: customerTenantID, Credits: returnable, BizType: credit.BizReclaim,
		RefType: "customer_reclaim", RefID: customerTenantID, OperatorID: operatorID, Memo: memo,
	}); e != nil {
		return e
	}
	_, e := s.credit.AddTx(tx, credit.TxnInput{
		TenantID: agentID, Credits: returnable, BizType: credit.BizReclaim,
		RefType: "customer_reclaim", RefID: customerTenantID, OperatorID: operatorID, Memo: memo,
	})
	return e
}

// ── 节点模式删除返还(跨中心 saga;客户余额/算力 100% 代理预扣池出资,全额返还代理中心账户)──────────

func (s *Service) reclaimAndDeleteNode(customerTenantID int64) error {
	rec, err := s.prepareNodeReclaim(customerTenantID)
	if err != nil {
		return err // 本地软删/清零失败 → 整体失败(事务回滚,客户未删)
	}
	if rec == nil {
		return nil // 已删 / 无可返还 / 非企业:仅软删,无返还
	}
	if e := s.completeNodeReclaim(rec); e != nil {
		// 本地已软删 + 清零客户本地余额/算力 + 落 pending 记录;中心退回失败不阻断删除(客户已删),
		// 留 pending 由启动期对账 / 后续重试续做(中心按 refID 幂等),绝不丢代理的钱。
		s.log.Warn("node 删除返还:中心退回代理失败,已留 pending 待对账续做",
			zap.Int64("customer", customerTenantID), zap.Int64("ref", rec.RefID), zap.Error(e))
	}
	return nil
}

// prepareNodeReclaim 节点本地原子步:幂等软删客户 + 清零客户本地余额/算力 + 落 pending 返还记录。
// 返回待中心续做的记录;返回 nil 表示无需返还(已删且无 pending / 非企业 / 无余额)。
func (s *Service) prepareNodeReclaim(customerTenantID int64) (*NodeReclaimRecord, error) {
	var out *NodeReclaimRecord
	err := s.db.Transaction(func(tx *gorm.DB) error {
		var org struct {
			OrgType       string
			ParentAgentID int64
		}
		tx.Table("organizations").Select("org_type, parent_agent_id").
			Where("id = ?", customerTenantID).Scan(&org)
		res := tx.Exec("UPDATE organizations SET deleted_at = NOW() WHERE id = ? AND deleted_at IS NULL", customerTenantID)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			// 已被删:可能是上次 fed 失败留下的 pending → 取出供本次续做;否则无需返还。
			var existing NodeReclaimRecord
			if e := tx.Where("customer_tenant_id = ? AND status = ?", customerTenantID, NodeGrantPending).
				First(&existing).Error; e == nil {
				out = &existing
			}
			return nil
		}
		if org.OrgType != "enterprise" || org.ParentAgentID <= 0 {
			return nil // 仅软删,无归属代理
		}
		// 节点客户余额/算力 100% 代理出资(无平台赠予/客户自充/自购)→ 全额返还,且必须清零以维持「池==Σ客户本地」。
		var wb wallet.Balance
		var cents int64
		switch e := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("tenant_id = ?", customerTenantID).First(&wb).Error; {
		case e == nil:
			cents = wb.BalanceCents
		case errors.Is(e, gorm.ErrRecordNotFound):
			cents = 0
		default:
			return e
		}
		var cb credit.Balance
		var credits int64
		switch e := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("tenant_id = ?", customerTenantID).First(&cb).Error; {
		case e == nil:
			credits = cb.Credits
		case errors.Is(e, gorm.ErrRecordNotFound):
			credits = 0
		default:
			return e
		}
		if cents <= 0 && credits <= 0 {
			return nil // 无可返还,删除已完成
		}
		refID := NewBillRefID()
		if refID <= 0 {
			return errors.New("pricing: 生成删除返还流水号失败,请重试")
		}
		if cents > 0 {
			if _, e := s.wallet.DeductTx(tx, wallet.TxnInput{
				TenantID: customerTenantID, Cents: cents, BizType: wallet.BizReclaim,
				RefType: "customer_reclaim", RefID: refID, Memo: "删除客户·余额返还代理",
			}); e != nil {
				return e
			}
		}
		if credits > 0 {
			if _, e := s.credit.DeductTx(tx, credit.TxnInput{
				TenantID: customerTenantID, Credits: credits, BizType: credit.BizReclaim,
				RefType: "customer_reclaim", RefID: refID, Memo: "删除客户·算力返还代理",
			}); e != nil {
				return e
			}
		}
		rec := NodeReclaimRecord{
			CustomerTenantID: customerTenantID, RefID: refID,
			BalanceCents: cents, Credits: credits, Status: NodeGrantPending,
		}
		if e := tx.Create(&rec).Error; e != nil {
			return e
		}
		out = &rec
		return nil
	})
	return out, err
}

// completeNodeReclaim 节点 saga 续做:回中心 ReleaseNodePrepaid(扣预扣池 + 退回代理中心钱包/算力),成功标 completed。
// 中心按 (node{license}:delete_reclaim, refID) 幂等,fed 重试/对账续做不会重复退代理。
func (s *Service) completeNodeReclaim(rec *NodeReclaimRecord) error {
	if s.fed == nil {
		return errors.New("pricing: 节点未连接中心,无法返还代理")
	}
	if e := s.fed.ReclaimDeletedCustomer(rec.Credits, rec.BalanceCents, rec.RefID); e != nil {
		return e // record 仍 pending,启动对账 / 重试复用同 refID 续做
	}
	return s.db.Model(&NodeReclaimRecord{}).Where("id = ?", rec.ID).Update("status", NodeGrantCompleted).Error
}

// ReconcilePendingReclaims 节点启动期对账:把残留 pending 的删除返还记录续做(消除「本地已清零但中心退回未完成」漂移)。
func (s *Service) ReconcilePendingReclaims() {
	if !s.nodeMode || s.fed == nil {
		return
	}
	var pend []NodeReclaimRecord
	if err := s.db.Where("status = ?", NodeGrantPending).Find(&pend).Error; err != nil {
		s.log.Warn("node 删除返还对账:加载 pending 失败", zap.Error(err))
		return
	}
	for i := range pend {
		rec := pend[i]
		if err := s.completeNodeReclaim(&rec); err != nil {
			s.log.Warn("node 删除返还对账:续做失败(下次启动/重试再试)", zap.Int64("ref", rec.RefID), zap.Error(err))
		} else {
			s.log.Info("node 删除返还对账:pending 已续做完成", zap.Int64("ref", rec.RefID))
		}
	}
}

// ── 超管手工调账 ─────────────────────────────────────────────────────────────

// AdminAdjust 超管对某租户的余额/算力值做手工调账(正=增、负=减),原子。
// 减账时余额/算力不足则整笔回滚。
func (s *Service) AdminAdjust(tenantID, balanceCents, credits, operatorID int64, memo string) error {
	if tenantID <= 0 {
		return errors.New("pricing: 无效的租户")
	}
	if balanceCents == 0 && credits == 0 {
		return errors.New("pricing: 调账金额或算力值不能都为 0")
	}
	// 节点模式堵漏:禁止凭空【正向】加余额/算力(那等于本地造币,绕过代理中心额度)。
	// 节点给客户充值必须走 NodeGrantToCustomer(扣代理预扣池);此处只允许减账/纠错。
	if s.nodeMode && (balanceCents > 0 || credits > 0) {
		return errors.New("pricing: 节点模式禁止手工增发余额/算力,请用「给客户充值」(扣代理额度)")
	}
	if memo == "" {
		memo = "超管手工调账"
	}
	return s.db.Transaction(func(tx *gorm.DB) error {
		if balanceCents > 0 {
			if _, err := s.wallet.DepositTx(tx, wallet.TxnInput{
				TenantID: tenantID, Cents: balanceCents, BizType: wallet.BizAdminAdjust,
				RefType: "admin_adjust", OperatorID: operatorID, Memo: memo,
			}); err != nil {
				return err
			}
		} else if balanceCents < 0 {
			if _, err := s.wallet.DeductTx(tx, wallet.TxnInput{
				TenantID: tenantID, Cents: -balanceCents, BizType: wallet.BizAdminAdjust,
				RefType: "admin_adjust", OperatorID: operatorID, Memo: memo,
			}); err != nil {
				return err
			}
		}
		if credits > 0 {
			if _, err := s.credit.AddTx(tx, credit.TxnInput{
				TenantID: tenantID, Credits: credits, BizType: credit.BizAdminAdjust,
				RefType: "admin_adjust", OperatorID: operatorID, Memo: memo,
			}); err != nil {
				return err
			}
		} else if credits < 0 {
			if _, err := s.credit.DeductTx(tx, credit.TxnInput{
				TenantID: tenantID, Credits: -credits, BizType: credit.BizAdminAdjust,
				RefType: "admin_adjust", OperatorID: operatorID, Memo: memo,
			}); err != nil {
				return err
			}
		}
		return nil
	})
}

// ── 退款(冲销) ─────────────────────────────────────────────────────────────

// RefundByRef 按关联单据冲销最近一次分账:返还消费方(余额/算力值)+ 回收代理收益(尽力)+ 写反向分账。
// 由调用方在"生成失败 / 媒体驳回 / 外部下单失败"时调用,保证一次。
func (s *Service) RefundByRef(refType string, refID int64) error {
	if s.nodeMode {
		// 节点模式:必须双账本冲销(都按 ref 幂等,各做一次即安全):
		//   ① 本地反向冲销客户钱包/算力(node 本地已落库的客户扣费 + 本地分账)——
		//      原实现遗漏此步、只转发中心,导致 saga ②失败时"客户本地被扣却永不退、钱凭空消失";
		//   ② 回中心冲销代理批发(node ② 步若曾成功扣过中心)。
		// 两种触发场景都正确覆盖:
		//   - saga ②失败(中心从未扣)→ 本地返还 + 中心退款 no-op;
		//   - 生成成功后任务失败/媒体驳回(本地+中心都扣过)→ 两边都冲销。
		localErr := s.refundLocalByRef(refType, refID)
		if localErr != nil {
			// 本地账本冲销失败(DB 瞬时故障等)同样落 outbox 重试:客户的钱不能因一次抖动永久少退。
			s.enqueueRefundOutbox("local:"+refType, refID, localErr)
		}
		kind := "credit"
		switch refType {
		case "media_order":
			kind = "media"
		case "image_job":
			kind = "image"
		case ActionImageAnnotate:
			// 图片标注独立动作,独占 node{license}:image_annotate 桶,退款须回同桶冲销(与 consume 对称);
			// 否则落默认 "credit" 桶会被中心拒/错配。命名空间隔离保证不会冲销到 image_job 行。
			kind = ActionImageAnnotate
		case "metric_task":
			kind = "metric"
		case "article":
			kind = "article"
		}
		centerErr := s.fed.Refund(kind, refID)
		if centerErr != nil {
			// 中心冲销失败落 outbox 重试(中心按 ref 幂等):代理批发不再因瞬时故障永久少退。
			s.enqueueRefundOutbox(kind, refID, centerErr)
		}
		if localErr != nil {
			return localErr // 客户的钱更关键:本地返还失败优先上报
		}
		return centerErr
	}
	if err := s.refundLocalByRef(refType, refID); err != nil {
		s.enqueueRefundOutbox("local:"+refType, refID, err) // 中心形态同样兜底重试
		return err
	}
	return nil
}

// refundLocalByRef 在【本地 DB】按 refType+refID 冲销最近一次正向分账:返还消费方余额/算力 +
// 回收代理收益(尽力)+ 写反向分账明细;已存在反向冲销则幂等跳过。
// 中心形态直接用它;节点形态由 RefundByRef 在「本地账本」步骤调用(另叠加中心冲销)。
func (s *Service) refundLocalByRef(refType string, refID int64) error {
	// 取该 ref 的全部分账行,按【净额】(Σ正向扣费 − Σ已退冲销)决定是否还需退、退多少。
	// 用净额配对而非"存在任一负额行即跳过":避免同 ref 多次扣费(如 node saga charge→refund→重试charge)时,
	// 第二笔扣费因已有一条负额行被误判已退而漏退(F6,客户被多扣)。与 HasActiveCharge/nodeChargeAlreadySettled
	// 的 SUM 口径自洽;单笔常见路径(1正)行为与旧实现完全一致。
	//
	// 并发退款根治:读行、算净额、动账、写反向行【同一事务】,读行带 FOR UPDATE
	// (与 ChargeCreditConsumeOnce 同范式)。旧实现在事务外判定"是否已退",
	// 多个并发请求都能看到"尚未退款",随后各自把同一笔金额返还一次 = 重复退款(Critical)。
	// 第二个事务在行锁上阻塞,前者提交后重读看到净额≤0,幂等跳过。
	return s.db.Transaction(func(tx *gorm.DB) error {
		var rows []RevenueShare
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("ref_type = ? AND ref_id = ?", refType, refID).
			Order("id DESC").Find(&rows).Error; err != nil {
			return err
		}
		if len(rows) == 0 {
			return nil // 没扣过费,无需退
		}
		var netCents, netCredits, netCost, netSuper, netAgent int64
		var payer, agent int64
		var eventType string
		for _, r := range rows {
			netCents += r.GrossCents
			netCredits += r.GrossCredits
			netCost += r.PlatformCostCents
			netSuper += r.SuperProfitCents
			netAgent += r.AgentProfitCents
			// 取最近一条正向行的归属/事件名作为本次冲销归属(同 ref 各次扣费归属一致;rows 已按 id DESC)。
			if payer == 0 && (r.GrossCents > 0 || r.GrossCredits > 0) {
				payer, agent, eventType = r.PayerTenantID, r.AgentTenantID, r.EventType
			}
		}
		// 净额<=0:已全额退完(或从未净扣费)→ 幂等跳过,避免重复退款。
		if netCents <= 0 && netCredits <= 0 {
			return nil
		}
		if payer == 0 { // 兜底:有净额必有正向行;防御性取最近一行归属。
			payer, agent, eventType = rows[0].PayerTenantID, rows[0].AgentTenantID, rows[0].EventType
		}
		// 1. 返还消费方(按未退净额)。【必须互斥】:算力类扣费的分账行 GrossCredits>0 且 GrossCents>0
		// (后者仅作账目折算/展示,客户钱包从未被扣),只能退算力;媒体/钱包类 GrossCredits=0 才退钱包余额。
		// 若写成两个独立 if,算力退款会额外向钱包注入一笔从未扣过的余额=凭空造钱(违反不变量B)。反向分账(下方)
		// 仍写 -netCents/-netCredits 两者,账本归零与 HasActiveCharge/幂等口径不变,仅真实资金动作保持互斥。
		if netCredits > 0 {
			if _, err := s.credit.AddTx(tx, credit.TxnInput{
				TenantID: payer, Credits: netCredits, BizType: credit.BizRefund,
				RefType: refType, RefID: refID, Memo: "生成失败退还算力值",
			}); err != nil {
				return err
			}
		} else if netCents > 0 {
			if _, err := s.wallet.DepositTx(tx, wallet.TxnInput{
				TenantID: payer, Cents: netCents, BizType: wallet.BizRefund,
				RefType: refType, RefID: refID, Memo: "发文退款",
			}); err != nil {
				return err
			}
		}
		// 2. 回收代理收益(尽力:代理余额不足则记 warn 不阻断退款)
		if netAgent > 0 && agent > 0 {
			if _, err := s.wallet.DeductTx(tx, wallet.TxnInput{
				TenantID: agent, Cents: netAgent, BizType: wallet.BizRefund,
				RefType: refType, RefID: refID, Memo: "退款冲销分账收益",
			}); err != nil {
				s.log.Warn("refund: claw back agent earning failed (agent balance insufficient?)",
					zap.Int64("agent", agent), zap.Int64("amount", netAgent), zap.Error(err))
			}
		}
		// 3. 反向分账明细(负净额,使该 ref 净额归零;报表三项之和仍自洽)
		return tx.Create(&RevenueShare{
			EventType: eventType + "_refund", RefType: refType, RefID: refID,
			PayerTenantID: payer, AgentTenantID: agent,
			GrossCents: -netCents, GrossCredits: -netCredits,
			PlatformCostCents: -netCost, SuperProfitCents: -netSuper,
			AgentProfitCents: -netAgent,
		}).Error
	})
}

// ── 分账查询 + 提现 ──────────────────────────────────────────────────────────

// ListRevenue 分账明细分页。agentTenantID>0 按代理;=0 不限(超管对账)。
func (s *Service) ListRevenue(agentTenantID int64, page, pageSize int) ([]RevenueShare, int64, error) {
	if page <= 0 {
		page = 1
	}
	if pageSize <= 0 || pageSize > 200 {
		pageSize = 20
	}
	q := s.db.Model(&RevenueShare{})
	if agentTenantID > 0 {
		q = q.Where("agent_tenant_id = ?", agentTenantID)
	}
	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var rows []RevenueShare
	if err := q.Order("id DESC").Offset((page - 1) * pageSize).Limit(pageSize).Find(&rows).Error; err != nil {
		return nil, 0, err
	}
	return rows, total, nil
}

// AvailableEarnings 代理可提现额度 = 累计分账收益(含退款冲销负值)− 已占用(pending/approved/paid)提现额。
// 用于把提现限制在"差价收益"内,防止把充值进货本金当收益套现。展示/预检用(非事务);
// 提现真正扣款时务必用 availableEarningsTx 在锁内重算(防 TOCTOU)。
func (s *Service) AvailableEarnings(agentTenantID int64) (int64, error) {
	return s.availableEarningsTx(s.db, agentTenantID)
}

// availableEarningsTx 在给定 db/tx 句柄上计算可提现额度。提现事务内带钱包行锁调用,确保串行下读到最新占用。
func (s *Service) availableEarningsTx(db *gorm.DB, agentTenantID int64) (int64, error) {
	var earned int64
	if err := db.Model(&RevenueShare{}).
		Where("agent_tenant_id = ?", agentTenantID).
		Select("COALESCE(SUM(agent_profit_cents),0)").Scan(&earned).Error; err != nil {
		return 0, err
	}
	var locked int64
	if err := db.Model(&Withdrawal{}).
		Where("agent_tenant_id = ? AND status IN ?", agentTenantID,
			[]string{WithdrawPending, WithdrawApproved, WithdrawPaid}).
		Select("COALESCE(SUM(amount_cents),0)").Scan(&locked).Error; err != nil {
		return 0, err
	}
	if avail := earned - locked; avail > 0 {
		return avail, nil
	}
	return 0, nil
}

// RequestWithdrawal 代理发起提现:锁该代理钱包行串行 → 锁内重算可提现收益校验 → 扣减 + 落 pending(同事务)。
//
// 命门(资金安全):可提现额是 SUM 型上限(Σ分成 − Σ已占用提现),无法靠单行锁天然串行。若把校验放在
// 事务外(旧实现),并发多笔提现会各自读到同一旧 avail 都通过校验,再各自 DeductTx 扣钱包(钱包够即成功),
// 把充值进货本金当现金套现(上限=钱包余额)。故这里在事务内先 FOR UPDATE 锁住该代理钱包行,把同代理提现
// 排成串行,再在锁内重算 avail(能看到其它已提交的 pending 占用)校验,杜绝 TOCTOU 超提。
func (s *Service) RequestWithdrawal(agentTenantID, amountCents, operatorID int64) (*Withdrawal, error) {
	if amountCents <= 0 {
		return nil, errors.New("amount must be positive")
	}
	w := &Withdrawal{AgentTenantID: agentTenantID, AmountCents: amountCents, Status: WithdrawPending}
	err := s.db.Transaction(func(tx *gorm.DB) error {
		// 锁该代理钱包行,串行同代理的所有提现(DeductTx 也动此行,锁覆盖校验+扣款全程)。
		var bal wallet.Balance
		if e := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("tenant_id = ?", agentTenantID).First(&bal).Error; e != nil {
			if errors.Is(e, gorm.ErrRecordNotFound) {
				return fmt.Errorf("可提现收益不足:当前可提现 0.00 元") // 无钱包=无收益
			}
			return e
		}
		// 锁内重算可提现收益(只能提"差价分账收益",不能把充值进货本金套现)。
		avail, e := s.availableEarningsTx(tx, agentTenantID)
		if e != nil {
			return e
		}
		if amountCents > avail {
			return fmt.Errorf("可提现收益不足:当前可提现 %.2f 元", float64(avail)/100)
		}
		if _, e := s.wallet.DeductTx(tx, wallet.TxnInput{
			TenantID: agentTenantID, Cents: amountCents, BizType: wallet.BizWithdraw,
			RefType: "withdrawal", OperatorID: operatorID, Memo: "提现冻结",
		}); e != nil {
			return e
		}
		return tx.Create(w).Error
	})
	if err != nil {
		return nil, err
	}
	return w, nil
}

// ListWithdrawals agentTenantID>0 按代理;=0 为超管全量。
func (s *Service) ListWithdrawals(agentTenantID int64, page, pageSize int) ([]Withdrawal, int64, error) {
	if page <= 0 {
		page = 1
	}
	if pageSize <= 0 || pageSize > 200 {
		pageSize = 20
	}
	q := s.db.Model(&Withdrawal{})
	if agentTenantID > 0 {
		q = q.Where("agent_tenant_id = ?", agentTenantID)
	}
	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var rows []Withdrawal
	if err := q.Order("id DESC").Offset((page - 1) * pageSize).Limit(pageSize).Find(&rows).Error; err != nil {
		return nil, 0, err
	}
	return rows, total, nil
}

// ReviewWithdrawal 超管审批提现。approve=true → 标记已打款;false → 退回冻结金额并驳回。
//
// 命门(资金安全):必须【先 CAS 抢占状态(pending→终态)并校验 RowsAffected==1,后做退款副作用】。旧实现
// 把退款 DepositTx 放在 CAS 之前、且 CAS 不查 RowsAffected,导致并发可:① 双驳回→退款退两次;
// ② approve 与 reject 并发→既线下打款又退回钱包(双付)。现把状态翻转作为唯一抢占点,只有命中 1 行的那次
// 才执行退款,其余命中 0 行即报错回滚。
func (s *Service) ReviewWithdrawal(id, reviewerID int64, approve bool, note string) error {
	return s.db.Transaction(func(tx *gorm.DB) error {
		var w Withdrawal
		if err := tx.First(&w, id).Error; err != nil {
			return err
		}
		updates := map[string]any{"reviewer_id": reviewerID, "note": note}
		if approve {
			updates["status"] = WithdrawPaid
			updates["paid_at"] = gorm.Expr("CURRENT_TIMESTAMP")
		} else {
			updates["status"] = WithdrawRejected
		}
		// CAS 抢占:仅 pending→终态命中 1 行才算本次处理成功;并发/重复审批里其余命中 0 行→报错回滚。
		res := tx.Model(&Withdrawal{}).Where("id = ? AND status = ?", id, WithdrawPending).Updates(updates)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return errors.New("该提现申请已处理")
		}
		// 退款副作用置于 CAS 成功之后:只有抢占成功的那次驳回才退回冻结金额(金额/归属取自 w,状态翻转不影响)。
		if !approve {
			if _, e := s.wallet.DepositTx(tx, wallet.TxnInput{
				TenantID: w.AgentTenantID, Cents: w.AmountCents, BizType: wallet.BizRefund,
				RefType: "withdrawal", RefID: w.ID, Memo: "提现驳回退回",
			}); e != nil {
				return e
			}
		}
		return nil
	})
}

// ── 单代理单独加价(超管对某个代理的差价覆盖) ──────────────────────────────────
//
// 超管可对「某一个代理」单独配置进货差价,覆盖全局默认:
//   - 媒体:scope=platform, scope_id=代理租户ID, target=agent(无则继承全局 scope_id=0)
//   - 算力:level=agent, scope_id=代理租户ID(无则继承全局 scope_id=0)
// 解析时由 agentMarkup / agentCreditAmount 自动优先取单代理配置。

// DeleteRule 删除一条媒体差价规则(用于清除某代理的单独配置,回落全局)。
func (s *Service) DeleteRule(scope string, scopeID int64, target string) error {
	return s.db.Where("scope = ? AND scope_id = ? AND target = ?", scope, scopeID, target).
		Delete(&PricingRule{}).Error
}

// AgentCreditMarkup 某动作的算力进货档:成本/全局代理档/该代理覆盖值。
type AgentCreditMarkup struct {
	Action        string `json:"action"`
	Cost          int64  `json:"cost"`           // 平台成本(全局,只读参考)
	AgentGlobal   int64  `json:"agent_global"`   // 全局代理进货档(继承时生效)
	AgentOverride int64  `json:"agent_override"` // 该代理单独进货档(0=未设,继承全局)
}

// AgentMarkupView 超管查看/编辑某代理单独加价的聚合视图。
type AgentMarkupView struct {
	Credit           []AgentCreditMarkup `json:"credit"`
	MediaTiers       []Tier              `json:"media_tiers"`        // 该代理单独媒体差价(空=继承全局)
	MediaGlobalTiers []Tier              `json:"media_global_tiers"` // 全局媒体进货差价(参考)
}

// AgentMarkup 读取某代理的单独加价配置(含全局参考值,供前端占位/对比)。
func (s *Service) AgentMarkup(agentID int64) (*AgentMarkupView, error) {
	if agentID <= 0 {
		return nil, errors.New("pricing: 无效的代理")
	}
	view := &AgentMarkupView{Credit: []AgentCreditMarkup{}, MediaTiers: []Tier{}, MediaGlobalTiers: []Tier{}}
	for _, action := range []string{ActionArticle, ActionImage, ActionImageAnnotate, ActionMetric} {
		view.Credit = append(view.Credit, AgentCreditMarkup{
			Action:        action,
			Cost:          s.creditAmount(action, LevelCost, 0),
			AgentGlobal:   s.creditAmount(action, LevelAgent, 0),
			AgentOverride: s.creditAmount(action, LevelAgent, agentID),
		})
	}
	if r, _ := s.GetRule(ScopePlatform, agentID, LevelAgent); r != nil {
		view.MediaTiers = r.Tiers()
	}
	if r, _ := s.GetRule(ScopePlatform, 0, LevelAgent); r != nil {
		view.MediaGlobalTiers = r.Tiers()
	}
	return view, nil
}

// SaveAgentCreditMarkup 设某代理某动作的单独进货档;amount<=0 表示清除覆盖(回落全局)。
func (s *Service) SaveAgentCreditMarkup(agentID int64, action string, amount int64) error {
	if agentID <= 0 {
		return errors.New("pricing: 无效的代理")
	}
	if amount <= 0 {
		return s.db.Where("action = ? AND level = ? AND scope_id = ?", action, LevelAgent, agentID).
			Delete(&CreditPricing{}).Error
	}
	// 复用 SaveCreditPricing 的跨档校验(代理档 ≥ 成本、≤ 直客)。
	return s.SaveCreditPricing(action, LevelAgent, agentID, amount)
}

// SaveAgentMediaMarkup 设某代理的单独媒体差价;tiers 为空表示清除覆盖(回落全局)。
func (s *Service) SaveAgentMediaMarkup(agentID int64, tiers []Tier) error {
	if agentID <= 0 {
		return errors.New("pricing: 无效的代理")
	}
	if len(tiers) == 0 {
		return s.DeleteRule(ScopePlatform, agentID, LevelAgent)
	}
	return s.SaveRule(ScopePlatform, agentID, LevelAgent, tiers)
}

// ── 代理对其客户的差价(节点「差价配置」/ 代理端「差价与收益」共用同一份数据) ──────────────
//
// 与上面「超管→代理进货档」(LevelAgent)区分:这里是【代理→其客户】的售价层:
//   - 算力:level=agent_customer, scope_id=代理ID(ResolveCreditConsume 取此为客户应付)
//   - 媒体:scope=agent, scope_id=代理ID, target=agent_customer(ResolveMediaPrice 在进货价上再叠加)
// 独立节点本地编辑后经联邦端点回写中心(中心为权威),再 ExportForNode 同步回节点本地算价。

// AgentCustomerCreditMarkup 某动作:代理批发价(自己的进货成本)+ 代理对客户售价。
type AgentCustomerCreditMarkup struct {
	Action        string `json:"action"`
	Wholesale     int64  `json:"wholesale"`      // 代理批发价(进货成本;含该代理单独进货档,回落全局)——只读参考
	CustomerPrice int64  `json:"customer_price"` // 代理对客户售价(0=未设,客户即按进货价无加价)
}

// AgentCustomerPricingView 代理「对客户差价」配置的聚合视图(算力逐动作 + 媒体阶梯)。
type AgentCustomerPricingView struct {
	Credit     []AgentCustomerCreditMarkup `json:"credit"`
	MediaTiers []Tier                      `json:"media_tiers"` // 代理对客户媒体差价(空=不加价)
}

// AgentCustomerPricing 读取某代理「对其客户」的差价配置(算力售价 + 媒体阶梯,含批发价参考)。
func (s *Service) AgentCustomerPricing(agentID int64) (*AgentCustomerPricingView, error) {
	if agentID <= 0 {
		return nil, errors.New("pricing: 无效的代理")
	}
	view := &AgentCustomerPricingView{Credit: []AgentCustomerCreditMarkup{}, MediaTiers: []Tier{}}
	for _, action := range []string{ActionArticle, ActionImage, ActionImageAnnotate, ActionMetric} {
		view.Credit = append(view.Credit, AgentCustomerCreditMarkup{
			Action:        action,
			Wholesale:     s.agentCreditAmount(action, agentID),
			CustomerPrice: s.creditAmount(action, LevelAgentCustomer, agentID),
		})
	}
	if r, _ := s.GetRule(ScopeAgent, agentID, LevelAgentCustomer); r != nil {
		view.MediaTiers = r.Tiers()
	}
	return view, nil
}

// SaveAgentCustomerCredit 设代理对客户某动作售价(level=agent_customer);amount<=0 清除(回落进货价不加价)。
// 复用 SaveCreditPricing 的跨档校验:客户售价不得低于该代理进货档(否则代理亏损)。
func (s *Service) SaveAgentCustomerCredit(agentID int64, action string, amount int64) error {
	if agentID <= 0 {
		return errors.New("pricing: 无效的代理")
	}
	if amount <= 0 {
		return s.db.Where("action = ? AND level = ? AND scope_id = ?", action, LevelAgentCustomer, agentID).
			Delete(&CreditPricing{}).Error
	}
	return s.SaveCreditPricing(action, LevelAgentCustomer, agentID, amount)
}

// SaveAgentCustomerMedia 设代理对客户媒体差价(scope=agent, target=agent_customer);空清除(不加价)。
func (s *Service) SaveAgentCustomerMedia(agentID int64, tiers []Tier) error {
	if agentID <= 0 {
		return errors.New("pricing: 无效的代理")
	}
	if len(tiers) == 0 {
		return s.DeleteRule(ScopeAgent, agentID, LevelAgentCustomer)
	}
	return s.SaveRule(ScopeAgent, agentID, LevelAgentCustomer, tiers)
}

// AgentWholesaleCredit 某代理某动作的有效进货档(单独覆盖优先,回落全局)。供保存前预校验"客户价≥进货价"用。
func (s *Service) AgentWholesaleCredit(action string, agentID int64) int64 {
	return s.agentCreditAmount(action, agentID)
}

// ValidateMediaTiers 媒体差价阶梯合法性校验(落库前预校验,使"先校验后统一写"成为可能)。
func ValidateMediaTiers(tiers []Tier) error { return validateTiers(tiers) }

// EarningsByAgents 批量统计若干代理的累计分账收益(含退款冲销负值),用于列表展示。
func (s *Service) EarningsByAgents(ids []int64) (map[int64]int64, error) {
	out := map[int64]int64{}
	if len(ids) == 0 {
		return out, nil
	}
	type row struct {
		AgentTenantID int64
		Total         int64
	}
	var rows []row
	if err := s.db.Model(&RevenueShare{}).
		Select("agent_tenant_id, COALESCE(SUM(agent_profit_cents),0) AS total").
		Where("agent_tenant_id IN ?", ids).
		Group("agent_tenant_id").Scan(&rows).Error; err != nil {
		return nil, err
	}
	for _, r := range rows {
		out[r.AgentTenantID] = r.Total
	}
	return out, nil
}

// ── 新建代理时预置默认「代理对其客户」差价 ────────────────────────────────────

// 默认「代理对其客户」媒体差价(在代理进货价基础上再加一层,空间适中,代理可改)。
// 小额固定保底、大额百分比递减,口径与超管默认一致。
var defaultAgentCustomerMediaTiers = []Tier{
	{MinCents: 0, MaxCents: 500, Type: TierFixed, Value: 100},         // 0–5 元   +1 元
	{MinCents: 500, MaxCents: 2000, Type: TierFixed, Value: 300},      // 5–20 元  +3 元
	{MinCents: 2000, MaxCents: 5000, Type: TierFixed, Value: 600},     // 20–50 元 +6 元
	{MinCents: 5000, MaxCents: 20000, Type: TierPercent, Value: 20},   // 50–200 元 +20%
	{MinCents: 20000, MaxCents: 100000, Type: TierPercent, Value: 18}, // 200–1000 元 +18%
	{MinCents: 100000, MaxCents: 0, Type: TierPercent, Value: 15},     // 1000 元以上 +15%
}

// 默认「代理对其客户」算力档(略高于全局代理进货档,保证代理有正利润)。
var defaultAgentCustomerCredit = map[string]int64{
	ActionArticle:       12,
	ActionImage:         5,
	ActionImageAnnotate: 5, // 与 image 同款历史量纲默认:低于进货档时被 SaveCreditPricing 跨档校验【拒绝跳过】
	// （非夹紧）→ 新代理标注默认零加价(回落进货价),代理可在代理端自配;存量代理由迁移 0127 继承其 image 配置
	ActionMetric: 18,
}

// SeedAgentDefaults 新建代理后预置一套默认的「代理对其客户」差价(媒体 + 算力),
// 让代理开箱即有合理利润;代理可在代理端自行调整。最佳努力,失败由调用方决定是否忽略。
func (s *Service) SeedAgentDefaults(agentID int64) error {
	if agentID <= 0 {
		return errors.New("pricing: 无效的代理")
	}
	if err := s.SaveRule(ScopeAgent, agentID, LevelAgentCustomer, defaultAgentCustomerMediaTiers); err != nil {
		return err
	}
	// 算力默认档逐项容错:某动作因全局进货档异常高而校验失败时,跳过该项(回落代理进货档),
	// 不影响其它动作与媒体差价的预置。
	for action, amount := range defaultAgentCustomerCredit {
		if err := s.SaveCreditPricing(action, LevelAgentCustomer, agentID, amount); err != nil {
			s.log.Warn("seed agent default credit skipped",
				zap.Int64("agent", agentID), zap.String("action", action), zap.Error(err))
		}
	}
	return nil
}

// ── 代理流水「目标企业」读时解析 ──────────────────────────────────────────────
//
// 代理钱包/算力流水只存 (biz_type, ref_type, ref_id),列表展示时按 ref 语义反查这笔账
// 对应的客户企业(代理给谁充值/赚了谁的差价),不落库、不迁移,纯展示增强。

// PayerOfRef 中心侧:按分账事件 (ref_type, ref_id) 查这笔账的付费客户(payer_tenant_id)。
// 代理 agent_earning/refund 行的 ref 与 revenue_shares 同源;同 ref 可能有 charge+refund
// 多行但 payer 一致,取任一行即可。查不到/异常返回 0(展示层跳过,绝不阻断列表)。
func (s *Service) PayerOfRef(refType string, refID int64) int64 {
	if refType == "" || refID <= 0 {
		return 0
	}
	var rs RevenueShare
	if err := s.db.Select("payer_tenant_id").
		Where("ref_type = ? AND ref_id = ?", refType, refID).
		First(&rs).Error; err != nil {
		return 0
	}
	return rs.PayerTenantID
}

// NodeResolveTxnCustomer 节点侧:把中心透传的代理流水行(ref_type/ref_id)解析成节点本地
// 「目标客户」租户 id。节点客户是节点本地实体(名称只在节点库),中心解析不出这类行,
// 由节点拿本地账册反查:
//
//	"node_grant"                        → node_grant_record(ref_id 同) → customer_tenant_id(代理给客户充值)
//	"node<lic>:article|image|metric"    → 本地 revenue_shares(event=credit_*, ref_id 同) → payer(客户消费/退款)
//	"node<lic>:media"                   → 本地 revenue_shares(event=media_publish) → payer
//	"node<lic>:convert"                 → node_convert_record(ref_id 同) → customer_tenant_id(客户余额兑算力)
//
// 依据:节点本地扣费与回中心计量共用同一 refID(ChargeCreditConsume 节点 saga / NodeGrantToCustomer),
// 中心只在 ref_type 上加 node<lic>: 前缀;故节点按「事件类型 + ref_id」即可无歧义反查。
// 解析不出返回 0(前端不显示目标企业)。
func (s *Service) NodeResolveTxnCustomer(refType string, refID int64) int64 {
	if refID <= 0 {
		return 0
	}
	if refType == "node_grant" {
		var r NodeGrantRecord
		if err := s.db.Select("customer_tenant_id").Where("ref_id = ?", refID).First(&r).Error; err != nil {
			return 0
		}
		return r.CustomerTenantID
	}
	// "node<lic>:<suffix>":只认本节点形态的命名空间前缀,suffix 决定反查哪本账。
	i := strings.IndexByte(refType, ':')
	if i <= 4 || !strings.HasPrefix(refType, "node") {
		return 0
	}
	event := ""
	switch refType[i+1:] {
	case ActionArticle:
		event = EventCreditArticle
	case ActionImage:
		event = EventCreditImage
	case ActionImageAnnotate:
		event = EventCreditImageAnnotate // 图片标注独立动作/命名空间,反查目标客户须用 annotate 事件
	case ActionMetric:
		event = EventCreditMetric
	case "media":
		event = EventMediaPublish
	case "convert":
		var r NodeConvertRecord
		if err := s.db.Select("customer_tenant_id").Where("ref_id = ?", refID).First(&r).Error; err != nil {
			return 0
		}
		return r.CustomerTenantID
	default:
		return 0
	}
	var rs RevenueShare
	if err := s.db.Select("payer_tenant_id").
		Where("event_type = ? AND ref_id = ?", event, refID).
		First(&rs).Error; err != nil {
		return 0
	}
	return rs.PayerTenantID
}
