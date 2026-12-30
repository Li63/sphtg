// client.go 媒体采购网对外 HTTP 客户端。
//
// 全部接口都是 POST application/x-www-form-urlencoded,body 为 {response, sign, app_key}
// (加密/签名见 protocol.go)。响应为明文 JSON {errorCode, message, data, t[, status]},
// errorCode 为空字符串即业务成功。
package meiti

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/yuanxujie/geo-system/internal/pkg/logredact"
)

const defaultTimeout = 30 * time.Second

// 接口路径(对接文档约定)。
const (
	pathSyncResource  = "/api/companyResource/syncResource"
	pathReceive       = "/api/companyOrder/receive"
	pathApplyRefund   = "/api/companyOrder/applyRefund"
	pathOrderStatus   = "/api/companyOrder/getOrderStatus"
	pathWalletBalance = "/api/companyWallet/walletBalance"
	pathOrderRewrite  = "/api/companyOrder/getOrderRewrite"
)

// Client 媒体广场对外 HTTP 客户端。
//
// 由 Service 在每次调用前用最新凭证构造,凭证体量极小,确保超管刚改完密钥即生效。
type Client struct {
	baseURL   string
	appKey    string
	protocol  string
	appSecret string
	http      *http.Client
}

const (
	ProtocolLegacy         = "legacy"
	ProtocolKuaiyibo       = "kuaiyibo"
	ProtocolChaojimeijieV2 = "chaojimeijie_v2"
)

func effectiveProtocol(protocol, baseURL string) string {
	if protocol = strings.TrimSpace(protocol); protocol != "" {
		return protocol
	}
	if isKuaiyiboBaseURL(baseURL) {
		return ProtocolKuaiyibo
	}
	return ProtocolLegacy
}

func isKuaiyiboBaseURL(baseURL string) bool {
	u, err := url.Parse(baseURL)
	if err != nil {
		return false
	}
	host := strings.ToLower(strings.TrimSpace(u.Hostname()))
	return host == "kuaiyibo.cn" || strings.HasSuffix(host, ".kuaiyibo.cn")
}

func (c *Client) isKuaiyiboV2() bool {
	return c != nil && effectiveProtocol(c.protocol, c.baseURL) == ProtocolKuaiyibo
}

func (c *Client) isChaojimeijieV2() bool {
	return c != nil && c.protocol == ProtocolChaojimeijieV2
}

func supportsRefundAPI(baseURL string) bool {
	return effectiveProtocol("", baseURL) != ProtocolKuaiyibo
}

// kuaiyiboEnvelope 是快易播 3.0 的通用明文 JSON 响应。
type kuaiyiboEnvelope struct {
	Success      bool               `json:"success"`
	Message      string             `json:"message"`
	Status       int                `json:"status"`
	Data         json.RawMessage    `json:"data"`
	ResponseData json.RawMessage    `json:"response_data"`
	OrderID      any                `json:"order_id"`
	Balance      json.RawMessage    `json:"balance"`
	Pagination   kuaiyiboPagination `json:"pagination"`
}

// kuaiyiboPagination 兼容线上把分页数字返回成 JSON 字符串的情况（文档标注为 int）。
type kuaiyiboPagination struct {
	CurrentPage int `json:"current_page"`
	LastPage    int `json:"last_page"`
	PerPage     int `json:"per_page"`
	Total       int `json:"total"`
}

func (p *kuaiyiboPagination) UnmarshalJSON(data []byte) error {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	p.CurrentPage = rawJSONInt(raw["current_page"])
	p.LastPage = rawJSONInt(raw["last_page"])
	p.PerPage = rawJSONInt(raw["per_page"])
	p.Total = rawJSONInt(raw["total"])
	return nil
}

func rawJSONInt(raw json.RawMessage) int {
	if len(raw) == 0 || string(raw) == "null" {
		return 0
	}
	var n int
	if json.Unmarshal(raw, &n) == nil {
		return n
	}
	var text string
	if json.Unmarshal(raw, &text) == nil {
		n, _ = strconv.Atoi(strings.TrimSpace(text))
	}
	return n
}

func rawJSONFloat(raw json.RawMessage) float64 {
	if len(raw) == 0 || string(raw) == "null" {
		return 0
	}
	var n float64
	if json.Unmarshal(raw, &n) == nil {
		return n
	}
	var text string
	if json.Unmarshal(raw, &text) == nil {
		n, _ = strconv.ParseFloat(strings.TrimSpace(text), 64)
	}
	return n
}

// kuaiyiboRequest 调用快易播 3.0 REST 接口。appKey 字段在该协议中实际保存 token。
func (c *Client) kuaiyiboRequest(ctx context.Context, method, path string, params url.Values) (*kuaiyiboEnvelope, error) {
	if c == nil || c.appKey == "" {
		return nil, errors.New("快易播 Token 未配置")
	}
	if c.baseURL == "" {
		return nil, errors.New("媒体广场接口地址未配置")
	}
	u, err := url.Parse(c.baseURL + path)
	if err != nil {
		return nil, fmt.Errorf("快易播接口地址无效: %w", err)
	}
	q := u.Query()
	q.Set("token", c.appKey)
	var body io.Reader
	if method == http.MethodGet {
		for k, vals := range params {
			for _, v := range vals {
				q.Add(k, v)
			}
		}
	} else {
		body = strings.NewReader(params.Encode())
	}
	u.RawQuery = q.Encode()
	req, err := http.NewRequestWithContext(ctx, method, u.String(), body)
	if err != nil {
		return nil, err
	}
	if method != http.MethodGet {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("快易播请求失败: %s", logredact.RedactURLQueryInText(err.Error()))
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<22))
	var out kuaiyiboEnvelope
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("快易播响应解析失败: %w; body=%s", err, truncate(string(raw), 200))
	}
	if resp.StatusCode >= 400 || !out.Success {
		code := strconv.Itoa(resp.StatusCode)
		if out.Status != 0 {
			code = strconv.Itoa(out.Status)
		}
		return &out, &APIError{Code: code, Message: firstText(out.Message, http.StatusText(resp.StatusCode)), HTTP: resp.StatusCode}
	}
	return &out, nil
}

func firstText(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return "请求失败"
}

// NewClient 用接口基址 + app_key 构造。baseURL 必填(测试/正式由它区分)。
func NewClient(baseURL, appKey string) *Client {
	return &Client{
		baseURL: strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		appKey:  strings.TrimSpace(appKey),
		http:    &http.Client{Timeout: defaultTimeout},
	}
}

// APIError 上游返回非空 errorCode 时的封装。
type APIError struct {
	opaque  bool
	Code    string `json:"code"`
	Message string `json:"message"`
	HTTP    int    `json:"-"`
}

func (e *APIError) Error() string {
	if e.opaque {
		return "媒体广场请求未通过，请核对信息或联系管理员"
	}
	return fmt.Sprintf("媒体广场接口错误[%s]: %s", e.Code, e.Message)
}

// envelope 通用响应包装。data 可能是对象/数组/字符串,统一用 RawMessage。
type envelope struct {
	ErrorCode string          `json:"errorCode"`
	Message   string          `json:"message"`
	Data      json.RawMessage `json:"data"`
	Status    int             `json:"status"` // getOrderStatus 专用状态码
	T         int64           `json:"t"`
}

// post 加密签名后 POST,解析 JSON 响应。errorCode 非空 → 返回 *APIError。
func (c *Client) post(ctx context.Context, path string, data map[string]string) (*envelope, error) {
	if c == nil || c.appKey == "" {
		return nil, errors.New("媒体广场凭证未配置,请在超管端「媒体广场」设置中填写 app_key 与接口地址")
	}
	if c.baseURL == "" {
		return nil, errors.New("媒体广场接口地址未配置")
	}
	payload, err := encryptRequest(c.appKey, data)
	if err != nil {
		return nil, err
	}
	form := url.Values{}
	form.Set("response", payload.Response)
	form.Set("sign", payload.Sign)
	form.Set("app_key", payload.AppKey)

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+path, bytes.NewBufferString(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("媒体广场请求失败: %s", logredact.RedactURLQueryInText(err.Error()))
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<22))
	if resp.StatusCode >= 500 {
		return nil, &APIError{HTTP: resp.StatusCode, Message: truncate(string(raw), 200)}
	}
	var out envelope
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("媒体广场响应解析失败: %w; body=%s", err, truncate(string(raw), 200))
	}
	if strings.TrimSpace(out.ErrorCode) != "" {
		return &out, &APIError{Code: out.ErrorCode, Message: out.Message, HTTP: resp.StatusCode}
	}
	return &out, nil
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}
