package payment

import (
	"crypto/md5"
	"encoding/hex"
	"errors"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
)

// yipayProvider 易支付(彩虹版协议:页面跳转 submit.php + MD5 签名)。
//
// 配置(config map):
//
//	gateway_url —— 易支付站点基址,如 https://pay.example.com/(内部拼 submit.php / 验签)
//	pid         —— 商户 ID
//	key         —— 商户通信密钥(MD5 签名用)
//
// 聚合收银台:页面跳转不带 type,跳到易支付收银台让用户自选微信/支付宝。
type yipayProvider struct {
	gatewayURL string
	pid        string
	key        string
}

func newYipayProvider(cfg map[string]string) (Provider, error) {
	p := &yipayProvider{
		gatewayURL: strings.TrimRight(strings.TrimSpace(cfg["gateway_url"]), "/"),
		pid:        strings.TrimSpace(cfg["pid"]),
		key:        strings.TrimSpace(cfg["key"]),
	}
	if p.gatewayURL == "" || p.pid == "" || p.key == "" {
		return nil, errors.New("yipay: gateway_url/pid/key 必填")
	}
	return p, nil
}

func (p *yipayProvider) Code() string { return ChannelYipay }

func (p *yipayProvider) CreatePay(ctx PayContext) (*PayResult, error) {
	params := map[string]string{
		"pid":          p.pid,
		"out_trade_no": ctx.OrderNo,
		"notify_url":   ctx.NotifyURL,
		"return_url":   ctx.ReturnURL,
		"name":         ctx.Subject,
		"money":        yuanString(ctx.AmountCents),
		"sign_type":    "MD5",
	}
	// 聚合通道按支付方式选 type;留空则走易支付收银台让用户自选。
	if t := yipayType(ctx.Method); t != "" {
		params["type"] = t
	}
	params["sign"] = yipaySign(params, p.key)

	q := url.Values{}
	for k, v := range params {
		q.Set(k, v)
	}
	payURL := p.gatewayURL + "/submit.php?" + q.Encode()
	return &PayResult{PayURL: payURL}, nil
}

func (p *yipayProvider) VerifyNotify(r *http.Request) (*NotifyResult, string, error) {
	_ = r.ParseForm() // 易支付通知多为 GET,也兼容 POST form
	params := map[string]string{}
	for k, vs := range r.Form {
		if len(vs) > 0 {
			params[k] = vs[0]
		}
	}
	got := params["sign"]
	if got == "" || !strings.EqualFold(got, yipaySign(params, p.key)) {
		return nil, "", errors.New("yipay: 验签失败")
	}
	res := &NotifyResult{
		OrderNo:         params["out_trade_no"],
		ProviderOrderNo: params["trade_no"],
		Success:         params["trade_status"] == "TRADE_SUCCESS",
		Raw:             r.Form.Encode(),
	}
	if m := params["money"]; m != "" {
		res.AmountCents = yuanToCents(m)
	}
	// 易支付要求成功后明文回 "success"。
	return res, "success", nil
}

// yipaySign 易支付 MD5 签名:
//
//	stringA = 按 key 升序拼接的「非空、且不含 sign/sign_type」参数,形如 a=1&b=2
//	sign    = md5(stringA + 商户密钥) 的小写 hex
func yipaySign(params map[string]string, key string) string {
	keys := make([]string, 0, len(params))
	for k, v := range params {
		if k == "sign" || k == "sign_type" || v == "" {
			continue
		}
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var sb strings.Builder
	for i, k := range keys {
		if i > 0 {
			sb.WriteByte('&')
		}
		sb.WriteString(k)
		sb.WriteByte('=')
		sb.WriteString(params[k])
	}
	sb.WriteString(key)
	sum := md5.Sum([]byte(sb.String()))
	return hex.EncodeToString(sum[:])
}

// yipayType 把支付方式映射为易支付的 type 参数(空=走收银台让用户自选)。
func yipayType(method string) string {
	switch method {
	case MethodWechat:
		return "wxpay"
	case MethodAlipay:
		return "alipay"
	case MethodUnionpay:
		return "bank"
	}
	return ""
}

// yuanToCents 把元字符串(如 "1.00")转成分。解析失败返回 0。
func yuanToCents(yuan string) int64 {
	f, err := strconv.ParseFloat(strings.TrimSpace(yuan), 64)
	if err != nil {
		return 0
	}
	// +0.5 四舍五入,避免浮点截断(如 1.00*100=99.999…)
	if f < 0 {
		return int64(f*100 - 0.5)
	}
	return int64(f*100 + 0.5)
}
