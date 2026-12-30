package payment

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// wechatProvider 微信支付 Native(API v3,扫码支付)。
//
// 配置(config map):
//
//	mch_id              —— 商户号
//	app_id              —— 公众号/小程序/APP 的 appid
//	mch_cert_serial     —— 商户 API 证书序列号
//	mch_private_key     —— 商户 API 私钥 apiclient_key.pem(PEM 或裸 base64)
//	api_v3_key          —— APIv3 密钥(32 字节字符串),用于回调资源 AES-GCM 解密
//	platform_public_key —— 微信支付平台证书公钥(PEM/base64),用于回调验签
//
// 流程:
//
//	下单:POST /v3/pay/transactions/native(v3 鉴权头签名)→ 返回 code_url(二维码内容)
//	回调:验 Wechatpay-Signature(平台公钥)→ AES-GCM 解密 resource → trade_state=SUCCESS
type wechatProvider struct {
	mchID          string
	appID          string
	serialNo       string
	privateKey     *rsa.PrivateKey
	apiV3Key       []byte
	platformPubKey *rsa.PublicKey
	httpClient     *http.Client
}

const wechatAPIBase = "https://api.mch.weixin.qq.com"

// beijingZone 北京时区(+08:00)。time_expire 用它输出固定数字偏移,不受宿主机时区影响
// (UTC 宿主机用 time.RFC3339 会输出 "Z",可能被微信拒)。
var beijingZone = time.FixedZone("CST", 8*3600)

func newWechatProvider(cfg map[string]string) (Provider, error) {
	p := &wechatProvider{
		mchID:      strings.TrimSpace(cfg["mch_id"]),
		appID:      strings.TrimSpace(cfg["app_id"]),
		serialNo:   strings.TrimSpace(cfg["mch_cert_serial"]),
		apiV3Key:   []byte(strings.TrimSpace(cfg["api_v3_key"])),
		httpClient: &http.Client{Timeout: 15 * time.Second},
	}
	if p.mchID == "" || p.appID == "" || p.serialNo == "" || len(p.apiV3Key) != 32 {
		return nil, errors.New("wechat: mch_id/app_id/mch_cert_serial 必填,api_v3_key 须为 32 字节")
	}
	pk, err := parseRSAPrivateKey(strings.TrimSpace(cfg["mch_private_key"]))
	if err != nil {
		return nil, fmt.Errorf("wechat mch_private_key: %w", err)
	}
	p.privateKey = pk
	if pub := strings.TrimSpace(cfg["platform_public_key"]); pub != "" {
		pubk, err := parseRSAPublicKey(pub)
		if err != nil {
			return nil, fmt.Errorf("wechat platform_public_key: %w", err)
		}
		p.platformPubKey = pubk
	}
	return p, nil
}

func (p *wechatProvider) Code() string { return ChannelWechat }

func (p *wechatProvider) CreatePay(ctx PayContext) (*PayResult, error) {
	payload := map[string]any{
		"appid":        p.appID,
		"mchid":        p.mchID,
		"description":  ctx.Subject,
		"out_trade_no": ctx.OrderNo,
		"notify_url":   ctx.NotifyURL,
		"amount":       map[string]any{"total": ctx.AmountCents, "currency": "CNY"},
	}
	// time_expire 控制「最后可支付时刻」:到点微信自行拒付,杜绝过期后晚付。
	// 微信要求 RFC3339 且带【数字时区偏移】(如 +08:00);若用 time.RFC3339,UTC 宿主机会输出 "...Z",
	// 可能被微信拒。故统一转北京时区、用带数字偏移的 layout 输出 +08:00,与官方示例一致、不受宿主机时区影响。
	if !ctx.TimeExpire.IsZero() {
		payload["time_expire"] = ctx.TimeExpire.In(beijingZone).Format("2006-01-02T15:04:05-07:00")
	}
	body, _ := json.Marshal(payload)
	const urlPath = "/v3/pay/transactions/native"
	auth, err := p.buildAuthHeader(http.MethodPost, urlPath, string(body))
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequest(http.MethodPost, wechatAPIBase+urlPath, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", auth)
	resp, err := p.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	respBody, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("wechat native 下单失败 HTTP %d: %s", resp.StatusCode, string(respBody))
	}
	var out struct {
		CodeURL string `json:"code_url"`
	}
	if err := json.Unmarshal(respBody, &out); err != nil {
		return nil, fmt.Errorf("wechat 下单响应解析失败: %w", err)
	}
	if out.CodeURL == "" {
		return nil, fmt.Errorf("wechat 下单未返回 code_url: %s", string(respBody))
	}
	return &PayResult{PayURL: out.CodeURL, Raw: string(respBody)}, nil
}

func (p *wechatProvider) VerifyNotify(r *http.Request) (*NotifyResult, string, error) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		return nil, "", err
	}
	// 1. 验签(平台公钥)。message = timestamp\nnonce\nbody\n
	ts := r.Header.Get("Wechatpay-Timestamp")
	nonce := r.Header.Get("Wechatpay-Nonce")
	sig := r.Header.Get("Wechatpay-Signature")
	if p.platformPubKey != nil {
		if ts == "" || nonce == "" || sig == "" {
			return nil, "", errors.New("wechat: 回调缺少验签头")
		}
		msg := ts + "\n" + nonce + "\n" + string(body) + "\n"
		if err := rsaVerifySHA256(p.platformPubKey, msg, sig); err != nil {
			return nil, "", fmt.Errorf("wechat: 回调验签失败: %w", err)
		}
	}
	// 2. 解析外层 + AES-GCM 解密 resource。
	var env struct {
		EventType string `json:"event_type"`
		Resource  struct {
			Algorithm      string `json:"algorithm"`
			Ciphertext     string `json:"ciphertext"`
			Nonce          string `json:"nonce"`
			AssociatedData string `json:"associated_data"`
		} `json:"resource"`
	}
	if err := json.Unmarshal(body, &env); err != nil {
		return nil, "", fmt.Errorf("wechat: 回调解析失败: %w", err)
	}
	plain, err := p.decryptResource(env.Resource.Ciphertext, env.Resource.Nonce, env.Resource.AssociatedData)
	if err != nil {
		return nil, "", err
	}
	var data struct {
		OutTradeNo    string `json:"out_trade_no"`
		TransactionID string `json:"transaction_id"`
		TradeState    string `json:"trade_state"`
		Amount        struct {
			Total int64 `json:"total"`
		} `json:"amount"`
	}
	if err := json.Unmarshal(plain, &data); err != nil {
		return nil, "", fmt.Errorf("wechat: 资源解析失败: %w", err)
	}
	res := &NotifyResult{
		OrderNo:         data.OutTradeNo,
		ProviderOrderNo: data.TransactionID,
		Success:         env.EventType == "TRANSACTION.SUCCESS" && data.TradeState == "SUCCESS",
		AmountCents:     data.Amount.Total,
		Raw:             string(plain),
	}
	// 微信要求成功后回 200 + {"code":"SUCCESS"}。
	return res, `{"code":"SUCCESS"}`, nil
}

// QueryOrder 主动查单(回调丢失兜底):GET /v3/pay/transactions/out-trade-no/{out_trade_no}?mchid=。
//
// v3 签名的 URL 必须含 query string,故 urlPath 整体(含 ?mchid=)既用于签名也用于请求。
// 响应若平台公钥已配则强校验签名(与回调同一密钥,生产已验证可用),未配则跳过(与 VerifyNotify 一致)。
// trade_state=SUCCESS 视为已支付;NOTPAY/CLOSED/USERPAYING 等为未成功。
func (p *wechatProvider) QueryOrder(outTradeNo string) (*NotifyResult, error) {
	urlPath := "/v3/pay/transactions/out-trade-no/" + outTradeNo + "?mchid=" + p.mchID
	auth, err := p.buildAuthHeader(http.MethodGet, urlPath, "")
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequest(http.MethodGet, wechatAPIBase+urlPath, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", auth)
	resp, err := p.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	respBody, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("wechat 查单失败 HTTP %d: %s", resp.StatusCode, string(respBody))
	}
	// 响应验签(平台公钥已配则强校验)。message = timestamp\nnonce\nbody\n
	if p.platformPubKey != nil {
		ts := resp.Header.Get("Wechatpay-Timestamp")
		nonce := resp.Header.Get("Wechatpay-Nonce")
		sig := resp.Header.Get("Wechatpay-Signature")
		if ts == "" || nonce == "" || sig == "" {
			return nil, errors.New("wechat: 查单响应缺少验签头")
		}
		msg := ts + "\n" + nonce + "\n" + string(respBody) + "\n"
		if err := rsaVerifySHA256(p.platformPubKey, msg, sig); err != nil {
			return nil, fmt.Errorf("wechat: 查单响应验签失败: %w", err)
		}
	}
	var data struct {
		OutTradeNo    string `json:"out_trade_no"`
		TransactionID string `json:"transaction_id"`
		TradeState    string `json:"trade_state"`
		Amount        struct {
			Total int64 `json:"total"`
		} `json:"amount"`
	}
	if err := json.Unmarshal(respBody, &data); err != nil {
		return nil, fmt.Errorf("wechat: 查单响应解析失败: %w", err)
	}
	return &NotifyResult{
		OrderNo:         data.OutTradeNo,
		ProviderOrderNo: data.TransactionID,
		Success:         data.TradeState == "SUCCESS",
		AmountCents:     data.Amount.Total,
		Raw:             string(respBody),
	}, nil
}

// buildAuthHeader 构造 v3 鉴权头:对 method\nurl\ntimestamp\nnonce\nbody\n 做 RSA-SHA256 签名。
func (p *wechatProvider) buildAuthHeader(method, urlPath, body string) (string, error) {
	ts := strconv.FormatInt(time.Now().Unix(), 10)
	nonce, err := randHexString(16)
	if err != nil {
		return "", err
	}
	message := method + "\n" + urlPath + "\n" + ts + "\n" + nonce + "\n" + body + "\n"
	sig, err := rsaSignSHA256(p.privateKey, message)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf(`WECHATPAY2-SHA256-RSA2048 mchid="%s",nonce_str="%s",signature="%s",timestamp="%s",serial_no="%s"`,
		p.mchID, nonce, sig, ts, p.serialNo), nil
}

// decryptResource AES-256-GCM 解密回调资源(APIv3 key 为密钥,ciphertext 为 base64,含尾部 tag)。
func (p *wechatProvider) decryptResource(ciphertextB64, nonce, associatedData string) ([]byte, error) {
	ciphertext, err := base64.StdEncoding.DecodeString(ciphertextB64)
	if err != nil {
		return nil, fmt.Errorf("wechat: ciphertext base64: %w", err)
	}
	block, err := aes.NewCipher(p.apiV3Key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	plain, err := aead.Open(nil, []byte(nonce), ciphertext, []byte(associatedData))
	if err != nil {
		return nil, fmt.Errorf("wechat: 资源解密失败: %w", err)
	}
	return plain, nil
}

func randHexString(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}
