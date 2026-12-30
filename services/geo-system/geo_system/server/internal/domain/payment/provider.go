package payment

import (
	"fmt"
	"net/http"
	"time"
)

// PayContext 发起一笔支付的上下文(由 Service 组装后传给 Provider)。
type PayContext struct {
	OrderNo     string    // 平台内部订单号
	AmountCents int64     // 金额(分)
	Subject     string    // 商品/订单标题
	Method      string    // 用户选择的支付方式(wechat/alipay/unionpay);聚合通道(易支付)据此选 type
	NotifyURL   string    // 异步回调地址(服务端,第三方 POST/GET 通知)
	ReturnURL   string    // 同步跳回地址(用户浏览器),部分通道需要
	ClientIP    string    // 终端 IP,部分通道需要
	TimeExpire  time.Time // 订单/二维码最后可支付时刻;零值=不限制。支持的通道下发给第三方(如微信 time_expire)
}

// PayResult 发起支付的结果。
type PayResult struct {
	PayURL          string // 二维码内容 / 收银台跳转 URL,前端据此展示二维码或跳转
	FormHTML        string // 自动提交表单 HTML(银联等 POST 网关用;前端写入新窗口自动提交)
	ProviderOrderNo string // 第三方预下单返回的流水号(可空)
	Raw             string // 原始返回(排查用)
}

// NotifyResult 回调解析 + 验签后的业务结果。
type NotifyResult struct {
	OrderNo         string // 平台内部订单号(从回调里取)
	ProviderOrderNo string // 第三方流水号
	Success         bool   // 是否支付成功
	AmountCents     int64  // 回调里的金额(分),Service 会与订单金额比对
	Raw             string // 原始回调报文
}

// Provider 一个收款通道的实现。各通道的签名/验签差异封装在内部。
//
// 约定:
//   - CreatePay 失败返回 error;成功返回可供前端使用的 PayURL。
//   - VerifyNotify 必须完成验签;验签失败返回 error(Service 据此拒绝,不入账)。
//     ackBody 是应答给第三方的报文(如易支付要回 "success"、微信要回 JSON)。
type Provider interface {
	Code() string
	CreatePay(ctx PayContext) (*PayResult, error)
	VerifyNotify(r *http.Request) (result *NotifyResult, ackBody string, err error)
}

// OrderQuerier 可选能力:支持主动查单的通道。
//
// 回调(notify_url)可能丢失(被防火墙拦 / 公网不可达 / 第三方重推也未达),导致用户已付款但订单永远 pending、
// 余额永不到账——这是真实资金风险。实现本接口的通道可被 sweeper 与「我已完成支付」按钮触发主动向第三方查单,
// 查到成功则走与回调【同一个】幂等入账出口,作为「回调 + 查单」双保险里的查单侧。
// 通道未实现则降级为「仅靠回调入账 + 本地过期」。
type OrderQuerier interface {
	// QueryOrder 用平台内部订单号向第三方查单。返回 NotifyResult(Success=已支付成功;AmountCents=第三方侧金额,
	// 调用方据此与本地订单金额比对防篡改)。查不到/网络错返回 error,调用方静默重试。
	QueryOrder(outTradeNo string) (*NotifyResult, error)
}

// yuanString 把分转成元的两位小数字符串(多个通道金额字段用元,如 "1.00")。金额恒为正。
func yuanString(cents int64) string {
	if cents < 0 {
		cents = -cents
	}
	return fmt.Sprintf("%d.%02d", cents/100, cents%100)
}
