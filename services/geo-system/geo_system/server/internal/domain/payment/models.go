// Package payment 支付域:超管配置收款通道 + 充值订单 + 各通道 Provider 实现。
//
// 资金流(单一资金池):
//
//	企业/代理客户 → 发起充值(选通道)→ Provider 生成收银台/二维码 → 用户支付
//	→ 第三方异步回调 /api/v1/public/payment/notify/:channel → 验签 → 幂等入账
//	→ wallet.Deposit(biz=recharge)。
//
// 通道商户密钥以 AES-GCM 整体加密存 payment_channels.config_cipher,明文不落库。
package payment

import "time"

// Channel 收款通道配置(payment_channels)。每个 code 唯一一行。
type Channel struct {
	ID           int64     `gorm:"primaryKey" json:"id"`
	Code         string    `gorm:"column:code;size:20;not null" json:"code"`
	DisplayName  string    `gorm:"column:display_name;size:60;not null;default:''" json:"display_name"`
	Enabled      int       `gorm:"column:enabled;not null;default:0" json:"enabled"`
	ConfigCipher string    `gorm:"column:config_cipher;type:mediumtext" json:"-"` // 密文,绝不外泄
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}

func (Channel) TableName() string { return "payment_channels" }

// RechargeOrder 充值订单(recharge_orders)。
type RechargeOrder struct {
	ID              int64      `gorm:"primaryKey" json:"id"`
	OrderNo         string     `gorm:"column:order_no;size:40;not null" json:"order_no"`
	TenantID        int64      `gorm:"column:tenant_id;not null" json:"tenant_id"`
	UserID          int64      `gorm:"column:user_id;not null;default:0" json:"user_id"`
	AmountCents     int64      `gorm:"column:amount_cents;not null" json:"amount_cents"`
	Channel         string     `gorm:"column:channel;size:20;not null" json:"channel"`
	Method          string     `gorm:"column:method;size:20;not null;default:''" json:"method"`
	Status          string     `gorm:"column:status;size:20;not null;default:'pending'" json:"status"`
	ProviderOrderNo string     `gorm:"column:provider_order_no;size:100;not null;default:''" json:"provider_order_no"`
	PayURL          string     `gorm:"column:pay_url;size:1000;not null;default:''" json:"pay_url"`
	ExpireAt        *time.Time `gorm:"column:expire_at" json:"expire_at,omitempty"` // 订单/二维码过期时刻(下单时下发给通道的 time_expire)
	FormHTML        string     `gorm:"-" json:"form_html,omitempty"`                // 仅充值响应透传(银联自动提交表单),不入库
	NotifyRaw       string     `gorm:"column:notify_raw;type:text" json:"-"`
	PaidAt          *time.Time `json:"paid_at,omitempty"`
	CreatedAt       time.Time  `json:"created_at"`
	UpdatedAt       time.Time  `json:"updated_at"`
}

func (RechargeOrder) TableName() string { return "recharge_orders" }

// 通道 code。
const (
	ChannelYipay    = "yipay"    // 易支付(聚合,MD5)
	ChannelWechat   = "wechat"   // 微信支付 Native(v3)
	ChannelAlipay   = "alipay"   // 支付宝当面付/电脑网站支付(RSA2)
	ChannelUnionpay = "unionpay" // 银联全渠道网关(RSA + 证书)
)

// AllChannelCodes 已支持的通道(用于 admin 配置页展示固定列表)。
var AllChannelCodes = []string{ChannelYipay, ChannelWechat, ChannelAlipay, ChannelUnionpay}

// 支付方式(用户侧可选)。一个方式由 payment_method_routes 路由到某个已启用通道处理。
const (
	MethodWechat   = "wechat"
	MethodAlipay   = "alipay"
	MethodUnionpay = "unionpay"
)

// AllMethods 支持的支付方式(固定列表)。
var AllMethods = []string{MethodWechat, MethodAlipay, MethodUnionpay}

// MethodRoute 支付方式 → 通道 路由(payment_method_routes)。
type MethodRoute struct {
	ID        int64     `gorm:"primaryKey" json:"id"`
	Method    string    `gorm:"column:method;size:20;not null" json:"method"`
	Enabled   int       `gorm:"column:enabled;not null;default:0" json:"enabled"`
	Channel   string    `gorm:"column:channel;size:20;not null;default:''" json:"channel"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

func (MethodRoute) TableName() string { return "payment_method_routes" }

func defaultMethodName(m string) string {
	switch m {
	case MethodWechat:
		return "微信支付"
	case MethodAlipay:
		return "支付宝"
	case MethodUnionpay:
		return "银联"
	}
	return m
}

// 订单状态。
const (
	StatusPending = "pending"
	StatusPaid    = "paid"
	StatusFailed  = "failed"
	StatusExpired = "expired"
)
