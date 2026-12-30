// Package credit 算力值域:每租户一条算力值余量 + 只增流水。
//
// 算力值用途:文章生成、图片生成扣费(P4 接入,消耗量按层级差价)。
// 来源:用余额按「全局固定兑换率」购买(BuyCredits);兑换率存 system_settings(billing 分类)。
// 对用户只呈现"算力值",绝不暴露 token / 模型等技术细节。
package credit

import "time"

// Balance 算力值余量(credit_balances)。每租户唯一一行。
type Balance struct {
	ID        int64     `gorm:"primaryKey" json:"id"`
	TenantID  int64     `gorm:"column:tenant_id;not null" json:"tenant_id"`
	Credits   int64     `gorm:"column:credits;not null;default:0" json:"credits"`
	Version   int64     `gorm:"column:version;not null;default:0" json:"-"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

func (Balance) TableName() string { return "credit_balances" }

// Transaction 算力值流水(credit_transactions),只增不改。
type Transaction struct {
	ID           int64     `gorm:"primaryKey" json:"id"`
	TenantID     int64     `gorm:"column:tenant_id;not null" json:"tenant_id"`
	Delta        int64     `gorm:"column:delta;not null" json:"delta"`
	CreditsAfter int64     `gorm:"column:credits_after;not null" json:"credits_after"`
	BizType      string    `gorm:"column:biz_type;size:30;not null" json:"biz_type"`
	RefType      string    `gorm:"column:ref_type;size:30;not null;default:''" json:"ref_type"`
	RefID        int64     `gorm:"column:ref_id;not null;default:0" json:"ref_id"`
	Memo         string    `gorm:"column:memo;size:255;not null;default:''" json:"memo"`
	OperatorID   int64     `gorm:"column:operator_id;not null;default:0" json:"operator_id"`
	CreatedAt    time.Time `json:"created_at"`

	// TargetTenantID/TargetTenantName 非持久展示字段:该笔流水的「目标企业」(代理给谁充值/送了谁新客赠礼等),
	// 由代理流水列表接口读时按 biz/ref 语义批量解析填充;零值=无目标企业(购买/调账等自身账务)。
	TargetTenantID   int64  `gorm:"-" json:"target_tenant_id,omitempty"`
	TargetTenantName string `gorm:"-" json:"target_tenant_name,omitempty"`
}

func (Transaction) TableName() string { return "credit_transactions" }

// biz_type 取值常量。
const (
	BizBuy                  = "buy"                    // 购买算力值入账
	BizConsumeArticle       = "consume_article"        // 文章生成扣减(P4)
	BizConsumeImage         = "consume_image"          // 图片生成扣减(P4)
	BizConsumeVideo         = "consume_video"          // 短视频生成按最终成片时长扣减
	BizConsumeImageAnnotate = "consume_image_annotate" // 图片标注扣减(独立动作,类同图片生成)
	BizConsumeMetric        = "consume_metric"         // AI 测评扣减(T2)
	BizRefund               = "refund"                 // 生成失败退还
	BizAdminAdjust          = "admin_adjust"           // 超管手工调账
	BizSignupGift           = "signup_gift"            // 新企业注册平台赠送
	BizGrantOut             = "agent_grant_out"        // 代理给客户充值:从代理扣减(P6 收尾)
	BizGrantIn              = "agent_grant_in"         // 代理给客户充值:入客户账户(P6 收尾)
	BizReclaim              = "customer_reclaim"       // 删除客户:把客户「代理注资」的算力返还归属代理(客户侧扣减/代理侧入账)
)
