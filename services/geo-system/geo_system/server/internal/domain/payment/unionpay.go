package payment

import (
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"html"
	"net/http"
	"sort"
	"strings"
	"time"

	"golang.org/x/crypto/pkcs12"
)

// unionpayProvider 银联全渠道网关支付(ACP 5.1.0,RSA 签名,前置网关 POST 表单)。
//
// 配置(config map):
//
//	mer_id            —— 商户号
//	sign_cert_pfx     —— 签名证书 .pfx(PKCS12)的 base64
//	sign_cert_pwd     —— .pfx 密码
//	verify_public_key —— 银联验签公钥/证书(PEM/base64),用于回调验签
//	gateway_url       —— 可选,默认生产前置网关
//
// 银联签名(signMethod=01 RSA):待签串 = 按 key 升序的 "k=v&..."(剔除 signature/空值),
// 取 SHA256 摘要的小写 hex,再 RSA-SHA256 对该 hex 串签名 → base64。验签为其逆。
//
// 注:生产应校验回调中的 signPubKeyCert 证书链(银联根证书)。此处用配置的验签公钥直验,
// 证书链校验待资质联调时补强(TODO)。
type unionpayProvider struct {
	merID        string
	gatewayURL   string
	privateKey   *rsa.PrivateKey
	certID       string
	verifyPubKey *rsa.PublicKey
}

const unionpayDefaultGateway = "https://gateway.95516.com/gateway/api/frontTransReq.do"

func newUnionpayProvider(cfg map[string]string) (Provider, error) {
	merID := strings.TrimSpace(cfg["mer_id"])
	pfxB64 := strings.TrimSpace(cfg["sign_cert_pfx"])
	pwd := cfg["sign_cert_pwd"]
	gw := strings.TrimSpace(cfg["gateway_url"])
	if gw == "" {
		gw = unionpayDefaultGateway
	}
	if merID == "" || pfxB64 == "" {
		return nil, errors.New("unionpay: mer_id/sign_cert_pfx 必填")
	}
	pfx, err := base64.StdEncoding.DecodeString(strings.NewReplacer("\n", "", "\r", "", " ", "").Replace(pfxB64))
	if err != nil {
		return nil, fmt.Errorf("unionpay sign_cert_pfx base64: %w", err)
	}
	key, cert, err := pkcs12.Decode(pfx, pwd)
	if err != nil {
		return nil, fmt.Errorf("unionpay 解析 .pfx 失败: %w", err)
	}
	rk, ok := key.(*rsa.PrivateKey)
	if !ok {
		return nil, errors.New("unionpay: .pfx 私钥非 RSA")
	}
	p := &unionpayProvider{
		merID:      merID,
		gatewayURL: gw,
		privateKey: rk,
		certID:     cert.SerialNumber.String(), // 证书序列号(十进制)
	}
	if vp := strings.TrimSpace(cfg["verify_public_key"]); vp != "" {
		pubk, err := parseRSAPublicKey(vp)
		if err != nil {
			return nil, fmt.Errorf("unionpay verify_public_key: %w", err)
		}
		p.verifyPubKey = pubk
	}
	return p, nil
}

func (p *unionpayProvider) Code() string { return ChannelUnionpay }

func (p *unionpayProvider) CreatePay(ctx PayContext) (*PayResult, error) {
	params := map[string]string{
		"version":      "5.1.0",
		"encoding":     "UTF-8",
		"signMethod":   "01",
		"txnType":      "01",
		"txnSubType":   "01",
		"bizType":      "000201",
		"channelType":  "07",
		"accessType":   "0",
		"merId":        p.merID,
		"orderId":      ctx.OrderNo,
		"txnTime":      time.Now().Format("20060102150405"),
		"txnAmt":       fmt.Sprintf("%d", ctx.AmountCents),
		"currencyCode": "156",
		"backUrl":      ctx.NotifyURL,
		"frontUrl":     ctx.ReturnURL,
		"certId":       p.certID,
	}
	sig, err := p.sign(params)
	if err != nil {
		return nil, err
	}
	params["signature"] = sig
	return &PayResult{FormHTML: buildAutoSubmitForm(p.gatewayURL, params)}, nil
}

func (p *unionpayProvider) VerifyNotify(r *http.Request) (*NotifyResult, string, error) {
	if err := r.ParseForm(); err != nil {
		return nil, "", err
	}
	params := map[string]string{}
	for k, vs := range r.Form {
		if len(vs) > 0 {
			params[k] = vs[0]
		}
	}
	sig := params["signature"]
	if sig == "" {
		return nil, "", errors.New("unionpay: 缺少 signature")
	}
	if p.verifyPubKey == nil {
		return nil, "", errors.New("unionpay: 未配置 verify_public_key,无法验签")
	}
	hexDigest := sha256HexOfSorted(params)
	if err := rsaVerifySHA256(p.verifyPubKey, hexDigest, sig); err != nil {
		return nil, "", fmt.Errorf("unionpay: 验签失败: %w", err)
	}
	res := &NotifyResult{
		OrderNo:         params["orderId"],
		ProviderOrderNo: params["queryId"],
		Success:         params["respCode"] == "00",
		AmountCents:     parseInt64(params["txnAmt"]),
		Raw:             r.Form.Encode(),
	}
	return res, "ok", nil
}

// sign 银联签名:SHA256(sorted) 的 hex,再 RSA-SHA256 对 hex 串签名 → base64。
func (p *unionpayProvider) sign(params map[string]string) (string, error) {
	return rsaSignSHA256(p.privateKey, sha256HexOfSorted(params))
}

// sha256HexOfSorted 对剔除 signature/空值、按 key 升序拼接的 "k=v&..." 求 SHA256 小写 hex。
func sha256HexOfSorted(params map[string]string) string {
	keys := make([]string, 0, len(params))
	for k, v := range params {
		if k == "signature" || v == "" {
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
	sum := sha256.Sum256([]byte(sb.String()))
	return hex.EncodeToString(sum[:])
}

// buildAutoSubmitForm 生成自动提交的 HTML 表单(POST 到网关)。前端写入新窗口即跳转。
func buildAutoSubmitForm(action string, params map[string]string) string {
	var sb strings.Builder
	sb.WriteString(`<!doctype html><html><head><meta charset="utf-8"></head>`)
	sb.WriteString(`<body onload="document.forms[0].submit()">`)
	sb.WriteString(`<form method="post" action="` + html.EscapeString(action) + `">`)
	for k, v := range params {
		sb.WriteString(`<input type="hidden" name="` + html.EscapeString(k) + `" value="` + html.EscapeString(v) + `">`)
	}
	sb.WriteString(`</form><p>正在跳转到银联收银台…</p></body></html>`)
	return sb.String()
}

func parseInt64(s string) int64 {
	var n int64
	for _, c := range strings.TrimSpace(s) {
		if c < '0' || c > '9' {
			return n
		}
		n = n*10 + int64(c-'0')
	}
	return n
}
