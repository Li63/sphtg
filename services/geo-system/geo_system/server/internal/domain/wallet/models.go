// Package wallet 余额钱包域:每租户一条余额(分)+ 只增流水。
//
// 余额用途:① 购买算力值 ② 媒体广场发文扣费(P4 接入)。
// 充值来源:超管支付通道(P2 接入)。代理/独立节点的客户支付也回中心入此账(单一资金池)。
package wallet

import "time"

// Balance 余额钱包(wallet_balances)。每租户唯一一行。
type Balance struct {
	ID           int64     `gorm:"primaryKey" json:"id"`
	TenantID     int64     `gorm:"column:tenant_id;not null" json:"tenant_id"`
	BalanceCents int64     `gorm:"column:balance_cents;not null;default:0" json:"balance_cents"`
	Version      int64     `gorm:"column:version;not null;default:0" json:"-"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}

func (Balance) TableName() string { return "wallet_balances" }

// Transaction 余额流水(wallet_transactions),只增不改。
type Transaction struct {
	ID           int64     `gorm:"primaryKey" json:"id"`
	TenantID     int64     `gorm:"column:tenant_id;not null" json:"tenant_id"`
	DeltaCents   int64     `gorm:"column:delta_cents;not null" json:"delta_cents"`
	BalanceAfter int64     `gorm:"column:balance_after;not null" json:"balance_after"`
	BizType      string    `gorm:"column:biz_type;size:30;not null" json:"biz_type"`
	RefType      string    `gorm:"column:ref_type;size:30;not null;default:''" json:"ref_type"`
	RefID        int64     `gorm:"column:ref_id;not null;default:0" json:"ref_id"`
	Memo         string    `gorm:"column:memo;size:255;not null;default:''" json:"memo"`
	OperatorID   int64     `gorm:"column:operator_id;not null;default:0" json:"operator_id"`
	CreatedAt    time.Time `json:"created_at"`

	// TargetTenantID/TargetTenantName 非持久展示字段:该笔流水的「目标企业」(代理给谁充值/赚了谁的差价等),
	// 由代理流水列表接口读时按 biz/ref 语义批量解析填充;零值=无目标企业(充值/兑换/调账等自身账务)。
	TargetTenantID   int64  `gorm:"-" json:"target_tenant_id,omitempty"`
	TargetTenantName string `gorm:"-" json:"target_tenant_name,omitempty"`
}

func (Transaction) TableName() string { return "wallet_transactions" }

// biz_type 取值常量。
const (
	BizRecharge       = "recharge"      // 充值入账(P2 支付回调)
	BizBuyCredit      = "buy_credit"    // 购买算力值扣减
	BizMediaPublish   = "media_publish" // 媒体广场发文扣减(P4)
	BizB2BShopOpen    = "b2b_shop_open"
	BizB2BNewsPublish = "b2b_news_publish"
	BizRefund         = "refund"           // 退款入账
	BizAgentEarning   = "agent_earning"    // 代理分账收益入账(P4)
	BizWithdraw       = "withdraw"         // 提现扣减(P4)
	BizAdminAdjust    = "admin_adjust"     // 超管手工调账
	BizGrantOut       = "agent_grant_out"  // 代理给客户充值:从代理钱包扣减(P6 收尾)
	BizGrantIn        = "agent_grant_in"   // 代理给客户充值:入客户钱包(P6 收尾)
	BizReclaim        = "customer_reclaim" // 删除客户:把客户「代理注资」的余额返还归属代理(客户侧扣减/代理侧入账)
)
