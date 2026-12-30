package payment

import (
	"crypto/rsa"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// alipayProvider 支付宝电脑网站支付(alipay.trade.page.pay,RSA2 签名,公钥模式)。
//
// 配置(config map):
//
//	app_id            —— 应用 APPID
//	private_key       —— 应用私钥(PKCS8/PKCS1,PEM 或裸 base64)
//	alipay_public_key —— 支付宝公钥(PKIX,PEM 或裸 base64)
//	gateway_url       —— 可选,默认 https://openapi.alipay.com/gateway.do
//
// 注:此处用「支付宝公钥」验签(非证书模式)。证书模式(app_cert_sn / alipay_root_cert_sn)
// 后续按需扩展。
type alipayProvider struct {
	appID      string
	privateKey *rsa.PrivateKey
	aliPubKey  *rsa.PublicKey
	gatewayURL string
}

func newAlipayProvider(cfg map[string]string) (Provider, error) {
	appID := strings.TrimSpace(cfg["app_id"])
	priv := strings.TrimSpace(cfg["private_key"])
	pub := strings.TrimSpace(cfg["alipay_public_key"])
	gw := strings.TrimSpace(cfg["gateway_url"])
	if gw == "" {
		gw = "https://openapi.alipay.com/gateway.do"
	}
	if appID == "" || priv == "" || pub == "" {
		return nil, errors.New("alipay: app_id/private_key/alipay_public_key 必填")
	}
	pk, err := parseRSAPrivateKey(priv)
	if err != nil {
		return nil, fmt.Errorf("alipay private_key: %w", err)
	}
	pubk, err := parseRSAPublicKey(pub)
	if err != nil {
		return nil, fmt.Errorf("alipay public_key: %w", err)
	}
	return &alipayProvider{appID: appID, privateKey: pk, aliPubKey: pubk, gatewayURL: gw}, nil
}

func (p *alipayProvider) Code() string { return ChannelAlipay }

func (p *alipayProvider) CreatePay(ctx PayContext) (*PayResult, error) {
	biz, _ := json.Marshal(map[string]string{
		"out_trade_no": ctx.OrderNo,
		"total_amount": yuanString(ctx.AmountCents),
		"subject":      ctx.Subject,
		"product_code": "FAST_INSTANT_TRADE_PAY",
	})
	params := map[string]string{
		"app_id":      p.appID,
		"method":      "alipay.trade.page.pay",
		"format":      "JSON",
		"charset":     "utf-8",
		"sign_type":   "RSA2",
		"timestamp":   time.Now().Format("2006-01-02 15:04:05"),
		"version":     "1.0",
		"notify_url":  ctx.NotifyURL,
		"return_url":  ctx.ReturnURL,
		"biz_content": string(biz),
	}
	sign, err := rsaSignSHA256(p.privateKey, signSourceContent(params))
	if err != nil {
		return nil, err
	}
	params["sign"] = sign
	q := url.Values{}
	for k, v := range params {
		q.Set(k, v)
	}
	// 电脑网站支付:GET 跳转网关即进支付宝收银台。
	return &PayResult{PayURL: p.gatewayURL + "?" + q.Encode()}, nil
}

func (p *alipayProvider) VerifyNotify(r *http.Request) (*NotifyResult, string, error) {
	if err := r.ParseForm(); err != nil {
		return nil, "", err
	}
	params := map[string]string{}
	for k, vs := range r.Form {
		if len(vs) > 0 {
			params[k] = vs[0]
		}
	}
	sign := params["sign"]
	if sign == "" {
		return nil, "", errors.New("alipay: 缺少 sign")
	}
	if err := rsaVerifySHA256(p.aliPubKey, signSourceContent(params), sign); err != nil {
		return nil, "", fmt.Errorf("alipay: 验签失败: %w", err)
	}
	st := params["trade_status"]
	res := &NotifyResult{
		OrderNo:         params["out_trade_no"],
		ProviderOrderNo: params["trade_no"],
		Success:         st == "TRADE_SUCCESS" || st == "TRADE_FINISHED",
		AmountCents:     yuanToCents(params["total_amount"]),
		Raw:             r.Form.Encode(),
	}
	return res, "success", nil
}
