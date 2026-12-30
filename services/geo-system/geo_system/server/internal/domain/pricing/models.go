// Package pricing 差价计费 + 三方分账。
//
// 两类计费:
//   - 算力值(文章/图片生成):消耗量按层级(cost<agent≤agent_customer / direct)。
//   - 媒体广场(发文):按底价区间阶梯加价(绝对值/百分比),逐级累加。
//
// 分账逐级累加:成本→平台、超管加价→超管收益、代理加价→代理收益(入代理 wallet,可提现)。
package pricing

import (
	"encoding/json"
	"time"
)

// ── 算力值档位 ──────────────────────────────────────────────────────────────

// CreditPricing 算力值各档每次消耗量(credit_pricing)。
type CreditPricing struct {
	ID        int64     `gorm:"primaryKey" json:"id"`
	Action    string    `gorm:"column:action;size:20;not null" json:"action"`
	Level     string    `gorm:"column:level;size:20;not null" json:"level"`
	ScopeID   int64     `gorm:"column:scope_id;not null;default:0" json:"scope_id"`
	Amount    int64     `gorm:"column:amount;not null;default:0" json:"amount"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

func (CreditPricing) TableName() string { return "credit_pricing" }

// ── 媒体差价规则 ────────────────────────────────────────────────────────────

// Tier 一个价格区间的加价规则。命中条件:MinCents <= 底价 < MaxCents(MaxCents=0 表示无上限)。
type Tier struct {
	MinCents int64  `json:"min_cents"`
	MaxCents int64  `json:"max_cents"`
	Type     string `json:"type"`  // fixed(绝对值,分) | percent(百分比,整数 50=50%)
	Value    int64  `json:"value"` // fixed:加价分;percent:百分比整数
}

// PricingRule 媒体差价规则(pricing_rules)。
type PricingRule struct {
	ID        int64           `gorm:"primaryKey" json:"id"`
	Scope     string          `gorm:"column:scope;size:20;not null" json:"scope"` // platform|agent
	ScopeID   int64           `gorm:"column:scope_id;not null;default:0" json:"scope_id"`
	Target    string          `gorm:"column:target;size:20;not null" json:"target"` // agent|direct|agent_customer
	TiersJSON json.RawMessage `gorm:"column:tiers_json;type:json" json:"tiers"`
	CreatedAt time.Time       `json:"created_at"`
	UpdatedAt time.Time       `json:"updated_at"`
}

func (PricingRule) TableName() string { return "pricing_rules" }

// Tiers 解析 TiersJSON。
func (r *PricingRule) Tiers() []Tier {
	var ts []Tier
	if len(r.TiersJSON) > 0 {
		_ = json.Unmarshal(r.TiersJSON, &ts)
	}
	return ts
}

// ── 分账明细 ────────────────────────────────────────────────────────────────

// RevenueShare 一次消费的三方分账(revenue_shares,只增)。
type RevenueShare struct {
	ID                int64     `gorm:"primaryKey" json:"id"`
	EventType         string    `gorm:"column:event_type;size:30;not null" json:"event_type"`
	RefType           string    `gorm:"column:ref_type;size:30;not null;default:''" json:"ref_type"`
	RefID             int64     `gorm:"column:ref_id;not null;default:0" json:"ref_id"`
	PayerTenantID     int64     `gorm:"column:payer_tenant_id;not null" json:"payer_tenant_id"`
	AgentTenantID     int64     `gorm:"column:agent_tenant_id;not null;default:0" json:"agent_tenant_id"`
	GrossCents        int64     `gorm:"column:gross_cents;not null" json:"gross_cents"`
	GrossCredits      int64     `gorm:"column:gross_credits;not null;default:0" json:"gross_credits"`
	PlatformCostCents int64     `gorm:"column:platform_cost_cents;not null;default:0" json:"platform_cost_cents"`
	SuperProfitCents  int64     `gorm:"column:super_profit_cents;not null;default:0" json:"super_profit_cents"`
	AgentProfitCents  int64     `gorm:"column:agent_profit_cents;not null;default:0" json:"agent_profit_cents"`
	CreatedAt         time.Time `json:"created_at"`
}

func (RevenueShare) TableName() string { return "revenue_shares" }

// ── 提现 ────────────────────────────────────────────────────────────────────

// Withdrawal 代理提现申请(withdrawals)。
type Withdrawal struct {
	ID            int64      `gorm:"primaryKey" json:"id"`
	AgentTenantID int64      `gorm:"column:agent_tenant_id;not null" json:"agent_tenant_id"`
	AmountCents   int64      `gorm:"column:amount_cents;not null" json:"amount_cents"`
	Status        string     `gorm:"column:status;size:20;not null;default:'pending'" json:"status"`
	ReviewerID    int64      `gorm:"column:reviewer_id;not null;default:0" json:"reviewer_id"`
	Note          string     `gorm:"column:note;size:500;not null;default:''" json:"note"`
	CreatedAt     time.Time  `json:"created_at"`
	UpdatedAt     time.Time  `json:"updated_at"`
	PaidAt        *time.Time `json:"paid_at,omitempty"`
}

func (Withdrawal) TableName() string { return "withdrawals" }

// ── 节点预付费:代理级预扣池 ──────────────────────────────────────────────────

// NodePrepaidPool 节点模式「充值即扣代理」的预扣池(node_prepaid_pool),按代理聚合(一代理一行)。
//
// 充值(代理给节点客户充值):1:1 扣代理中心算力/余额 → 转入本池(pool_credits/pool_cents += 充值额)。
// 消费(节点客户生成/发文):从本池按客户零售价核销(pool -= 零售),并把差价利润结给代理中心钱包;
//
//	不再二次扣代理中心算力/余额——代理中心额度全链路只在充值时扣一次,杜绝双扣。
//
// 退款:核销额回退本池(pool += 退回额)。
// 口径:pool_credits 为零售算力(与客户本地余额同口径);pool_cents 为零售分(媒体发文)。
type NodePrepaidPool struct {
	ID            int64     `gorm:"primaryKey" json:"id"`
	AgentTenantID int64     `gorm:"column:agent_tenant_id;not null" json:"agent_tenant_id"`
	PoolCredits   int64     `gorm:"column:pool_credits;not null;default:0" json:"pool_credits"`
	PoolCents     int64     `gorm:"column:pool_cents;not null;default:0" json:"pool_cents"`
	Version       int64     `gorm:"column:version;not null;default:0" json:"-"`
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
}

func (NodePrepaidPool) TableName() string { return "node_prepaid_pool" }

// NodeAmnestySeed 赦免幂等标记(node_amnesty_seed),按节点 license 一次性。
// 升级时把节点存量本地客户余额一次性写入预扣池(不补扣代理),据此防重复赦免。
type NodeAmnestySeed struct {
	ID            int64     `gorm:"primaryKey" json:"id"`
	LicenseID     int64     `gorm:"column:license_id;not null" json:"license_id"`
	AgentTenantID int64     `gorm:"column:agent_tenant_id;not null" json:"agent_tenant_id"`
	Credits       int64     `gorm:"column:credits;not null;default:0" json:"credits"`
	Cents         int64     `gorm:"column:cents;not null;default:0" json:"cents"`
	CreatedAt     time.Time `json:"created_at"`
}

func (NodeAmnestySeed) TableName() string { return "node_amnesty_seed" }

// NodeGrantRecord 节点本地「给客户充值」幂等流水(node_grant_record),仅节点库使用。
// 用客户端幂等键(IdemKey)去重 + 跟踪 saga 状态,使"丢响应后用户重试"复用同一 RefID(中心按 ref 幂等),
// 不会用新 refID 把代理重复扣费。
type NodeGrantRecord struct {
	ID               int64     `gorm:"primaryKey" json:"id"`
	IdemKey          string    `gorm:"column:idem_key;size:64;not null" json:"idem_key"`
	CustomerTenantID int64     `gorm:"column:customer_tenant_id;not null" json:"customer_tenant_id"`
	RefID            int64     `gorm:"column:ref_id;not null" json:"ref_id"`
	BalanceCents     int64     `gorm:"column:balance_cents;not null;default:0" json:"balance_cents"`
	Credits          int64     `gorm:"column:credits;not null;default:0" json:"credits"`
	Status           string    `gorm:"column:status;size:20;not null;default:'pending'" json:"status"`
	CreatedAt        time.Time `json:"created_at"`
	UpdatedAt        time.Time `json:"updated_at"`
}

func (NodeGrantRecord) TableName() string { return "node_grant_record" }

// NodeConvertRecord 节点本地「客户余额兑算力」幂等流水(node_convert_record),仅节点库使用。
// 与 NodeGrantRecord 同构:客户端幂等键去重 + 三态 saga,使「丢响应/崩溃后重试」复用同一 RefID
// (中心 ConvertCredits 按 ref 幂等),并支持启动期对 pending 续做/回滚,消除「池≠Σ客户本地」漂移。
type NodeConvertRecord struct {
	ID               int64     `gorm:"primaryKey" json:"id"`
	IdemKey          string    `gorm:"column:idem_key;size:64;not null" json:"idem_key"`
	CustomerTenantID int64     `gorm:"column:customer_tenant_id;not null" json:"customer_tenant_id"`
	RefID            int64     `gorm:"column:ref_id;not null" json:"ref_id"`
	SpendCents       int64     `gorm:"column:spend_cents;not null;default:0" json:"spend_cents"`
	Credits          int64     `gorm:"column:credits;not null;default:0" json:"credits"`
	Status           string    `gorm:"column:status;size:20;not null;default:'pending'" json:"status"`
	CreatedAt        time.Time `json:"created_at"`
	UpdatedAt        time.Time `json:"updated_at"`
}

func (NodeConvertRecord) TableName() string { return "node_convert_record" }

// NodeReclaimRecord 节点本地「删除客户→返还代理」幂等流水(node_reclaim_record),仅节点库使用。
// 节点删除客户时把该客户本地剩余余额/算力(节点客户的余额/算力 100% 由代理预扣池出资)全额返还归属代理:
// 本地把客户余额/算力扣到 0,中心 ReleaseNodePrepaid 扣回预扣池 + 退回代理中心钱包/算力。因 fed 跨网络不可与
// 本地事务原子,用本记录跟踪 saga(只用 pending/completed 两态:删除返还无"业务回滚"语义,fed 退回失败只续做不撤销),
// 使「fed 失败 / 崩溃」可在启动期对账续做。customer_tenant_id 唯一:软删 RowsAffected==1 闸门保证一客户至多一条。
type NodeReclaimRecord struct {
	ID               int64     `gorm:"primaryKey" json:"id"`
	CustomerTenantID int64     `gorm:"column:customer_tenant_id;not null" json:"customer_tenant_id"`
	RefID            int64     `gorm:"column:ref_id;not null" json:"ref_id"`
	BalanceCents     int64     `gorm:"column:balance_cents;not null;default:0" json:"balance_cents"`
	Credits          int64     `gorm:"column:credits;not null;default:0" json:"credits"`
	Status           string    `gorm:"column:status;size:20;not null;default:'pending'" json:"status"`
	CreatedAt        time.Time `json:"created_at"`
	UpdatedAt        time.Time `json:"updated_at"`
}

func (NodeReclaimRecord) TableName() string { return "node_reclaim_record" }

// 节点充值 / 兑换 saga 状态(复用同一组三态)。
const (
	NodeGrantPending    = "pending"
	NodeGrantCompleted  = "completed"
	NodeGrantRolledBack = "rolled_back"
)

// ── 常量 ────────────────────────────────────────────────────────────────────

const (
	ActionArticle = "article"
	ActionImage   = "image"
	ActionMetric  = "metric" // AI 测评(节点本地跑浏览器,按任务扣算力回中心)

	// ActionImageAnnotate 图片标注:与 article/image/metric 并列的【独立可计费动作】,有自己独立的算力值
	// 档位(credit_pricing action='image_annotate',全局种子见迁移 0126,默认同图片生成 40/80/120,可调)、
	// 独立分账事件(EventCreditImageAnnotate)、独立 credit 流水 biz(credit.BizConsumeImageAnnotate)。
	// 作为独立动作,节点回中心扣费天然落 node{license}:image_annotate 桶,与图片生成的 node{license}:image
	// 物理隔离 —— 根治此前「标注借用 image 动作」时 media_items.id 与 image_gen_jobs.id 在同桶重号被
	// nodeChargeAlreadySettled 误判已结算而漏扣漏分账(资金漏账)。本地扣费 refType 也复用此字符串。
	ActionImageAnnotate = "image_annotate"

	LevelCost          = "cost"
	LevelAgent         = "agent"
	LevelDirect        = "direct"
	LevelAgentCustomer = "agent_customer"

	ScopePlatform = "platform"
	ScopeAgent    = "agent"

	TierFixed   = "fixed"
	TierPercent = "percent"

	EventCreditArticle = "credit_article"
	EventCreditImage   = "credit_image"
	// EventCreditImageAnnotate 图片标注的分账事件。图片标注是独立可计费动作(ActionImageAnnotate,自有算力档),
	// 故有独立分账事件,分账对账按「图片生成 vs 图片标注」分列。映射见 creditConsumeEvent。
	// 退款行由 refundLocalByRef/RefundNodeConsume 读原事件 +"_refund" 自动镜像成 credit_image_annotate_refund。
	EventCreditImageAnnotate = "credit_image_annotate"
	EventCreditMetric        = "credit_metric"
	EventMediaPublish        = "media_publish"
	EventB2BShopOpen         = "b2b_shop_open"
	EventB2BNewsPublish      = "b2b_news_publish"

	WithdrawPending  = "pending"
	WithdrawApproved = "approved"
	WithdrawPaid     = "paid"
	WithdrawRejected = "rejected"
)

// RevenueSplit 一次计费解析出的金额拆分。
type RevenueSplit struct {
	GrossCents        int64 // 消费总额(分)
	GrossCredits      int64 // 算力值事件:消耗算力值(媒体事件 0)
	PlatformCostCents int64
	SuperProfitCents  int64
	AgentProfitCents  int64
	AgentTenantID     int64 // 0=直客
}
