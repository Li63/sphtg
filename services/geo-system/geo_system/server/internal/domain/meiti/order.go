// order.go 媒体广场订单相关的上游接口调用(receive / 状态 / 退稿 / 改稿 / 余额)。
//
// 本文件只负责"调上游 API",不负责审核、不写本地 publish_records — 编排在 service.go。
package meiti

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

var ErrManualRefundRequired = errors.New("本媒体源需人工退稿，请联系上游")

// ReceiveInput 一次发稿(下游 → 上游)。
//
// 我们直接同步上游资源并以上游 resource_id 作本地 id,因此下游/上游的 model_id、resource_id 相同。
// CustomerOrderID 用我方 publish_record.id,既作下游稿件 id,也作后续 getOrderStatus 的 order_id。
type ReceiveInput struct {
	ContentURL      string
	Owner           string
	Remark          string
	ProviderID      int64
	ModelID         int
	ResourceID      int64
	CustomerOrderID int64
	PriceType       int               // 微信/微博 必填(选哪一档分配价)
	SaleName        string            // 销售名,可空
	Prop            map[string]string // biaoti/neirong/laiyuan/miaoshu/leixing/...(由 service 按文章自适配构建)
}

// ReceiveResult receive 成功后的上游回执。
type ReceiveResult struct {
	ResourceOrderID  string
	ResourceOrderNum string
}

// Receive 发稿:POST /api/companyOrder/receive。
func (c *Client) Receive(ctx context.Context, in ReceiveInput) (*ReceiveResult, error) {
	if in.ModelID <= 0 || in.ResourceID <= 0 || in.CustomerOrderID <= 0 {
		return nil, errors.New("model_id/resource_id/customer_order_id 必填")
	}
	if c.isChaojimeijieV2() {
		return c.chaoReceive(ctx, in)
	}
	if c.isKuaiyiboV2() {
		title := strings.TrimSpace(in.Prop["biaoti"])
		content := strings.TrimSpace(in.Prop["neirong"])
		if title == "" || content == "" {
			return nil, errors.New("快易播发稿标题/正文必填")
		}
		resp, err := c.kuaiyiboRequest(ctx, http.MethodPost, "/api/media/post_order", url.Values{
			"title":       {title},
			"content":     {content},
			"resource_id": {strconv.FormatInt(in.ResourceID, 10)},
		})
		if err != nil {
			return nil, err
		}
		orderID := anyToStr(resp.OrderID) // 兼容 2.0 顶层 order_id
		if orderID == "" && len(resp.ResponseData) > 0 {
			var rows []map[string]any
			if err := json.Unmarshal(resp.ResponseData, &rows); err != nil {
				return nil, fmt.Errorf("解析快易播 response_data 失败: %w", err)
			}
			if len(rows) > 0 {
				orderID = anyToStr(rows[0]["order_id"])
			}
		}
		if orderID == "" {
			return nil, errors.New("快易播响应缺少 order_id")
		}
		return &ReceiveResult{ResourceOrderID: orderID, ResourceOrderNum: orderID}, nil
	}
	propJSON, err := json.Marshal(in.Prop)
	if err != nil {
		return nil, fmt.Errorf("构建 prop 失败: %w", err)
	}
	data := map[string]string{
		"model_id":          strconv.Itoa(in.ModelID),
		"resource_id":       strconv.FormatInt(in.ResourceID, 10),
		"customer_order_id": strconv.FormatInt(in.CustomerOrderID, 10),
		"customer_batch_id": strconv.FormatInt(in.CustomerOrderID, 10),
		"out_model_id":      strconv.Itoa(in.ModelID),
		"out_resource_id":   strconv.FormatInt(in.ResourceID, 10),
		"sale_id":           "0",
		"sale_name":         in.SaleName,
		"prop":              string(propJSON),
	}
	// 微信 / 微博 必须带 price_type,其他类型不传。
	if in.ModelID == ModelWeixin || in.ModelID == ModelWeibo {
		data["price_type"] = strconv.Itoa(in.PriceType)
	}
	resp, err := c.post(ctx, pathReceive, data)
	if err != nil {
		return nil, err
	}
	return parseReceiveResult(resp.Data)
}

// parseReceiveResult 解析 receive 返回的 data 数组首元素。
//
// 上游 resource_order_id 可能是字符串或数字,统一转字符串。
func parseReceiveResult(raw json.RawMessage) (*ReceiveResult, error) {
	if len(raw) == 0 {
		return nil, errors.New("上游响应缺少 data")
	}
	var items []map[string]any
	if err := json.Unmarshal(raw, &items); err != nil {
		// 个别实现可能直接返回对象而非数组,兜底再试一次。
		var single map[string]any
		if jerr := json.Unmarshal(raw, &single); jerr != nil {
			return nil, fmt.Errorf("解析 receive 响应失败: %w", err)
		}
		items = []map[string]any{single}
	}
	if len(items) == 0 {
		return nil, errors.New("上游响应 data 为空")
	}
	it := items[0]
	res := &ReceiveResult{
		ResourceOrderID:  anyToStr(it["resource_order_id"]),
		ResourceOrderNum: anyToStr(it["resource_order_num"]),
	}
	if res.ResourceOrderID == "" && res.ResourceOrderNum == "" {
		return nil, errors.New("上游响应缺少订单号")
	}
	return res, nil
}

// OrderStatusResult getOrderStatus 的结构化结果。
type OrderStatusResult struct {
	Status  int    // 1001 已安排 / 1002 已发布 / 1004 已退稿 / 1005 退单申请 / 1006 改稿中 / 1011 待安排
	Detail  string // data:回链 或 退稿原因
	Message string
}

// GetOrderStatus 查询稿件状态:POST /api/companyOrder/getOrderStatus。
func (c *Client) GetOrderStatus(ctx context.Context, modelID int, orderID int64) (*OrderStatusResult, error) {
	return c.GetOrderStatusWithExternal(ctx, modelID, orderID, "")
}

// GetOrderStatusWithExternal 查询订单状态。快易播按创建订单返回的外部 order_id 查询；
// 原协议仍按我方 customer_order_id 查询。
func (c *Client) GetOrderStatusWithExternal(ctx context.Context, modelID int, orderID int64, externalOrderID string) (*OrderStatusResult, error) {
	if modelID <= 0 || orderID <= 0 {
		return nil, errors.New("model_id/order_id 必填")
	}
	if c.isChaojimeijieV2() {
		order, err := c.chaoQueryOrder(ctx, modelID, orderID)
		if err != nil {
			return nil, err
		}
		return order.result()
	}
	if c.isKuaiyiboV2() {
		externalOrderID = strings.TrimSpace(externalOrderID)
		if externalOrderID == "" {
			return nil, errors.New("快易播订单缺少外部 order_id")
		}
		resp, err := c.kuaiyiboRequest(ctx, http.MethodGet, "/api/media/get_order_list", url.Values{
			"order_id": {externalOrderID},
		})
		if err != nil {
			return nil, err
		}
		var items []map[string]any
		if err := json.Unmarshal(resp.Data, &items); err != nil {
			return nil, fmt.Errorf("解析快易播订单状态失败: %w", err)
		}
		if len(items) == 0 {
			return nil, errors.New("快易播未找到该订单")
		}
		item := items[0]
		status := mapInt(item, "status")
		detail := mapStr(item, "response_message")
		switch status {
		case 1, 200:
			status = ExtPublished
		case 2, 400:
			status = ExtRejected
		default:
			status = ExtPending
		}
		return &OrderStatusResult{Status: status, Detail: detail, Message: detail}, nil
	}
	resp, err := c.post(ctx, pathOrderStatus, map[string]string{
		"model_id": strconv.Itoa(modelID),
		"order_id": strconv.FormatInt(orderID, 10),
	})
	if err != nil {
		return nil, err
	}
	return &OrderStatusResult{
		Status:  resp.Status,
		Detail:  rawToString(resp.Data),
		Message: resp.Message,
	}, nil
}

// ApplyRefund 退稿申请:POST /api/companyOrder/applyRefund。
//
// 我方下游/上游 model_id 相同,customer_model_id 与 model_id 取同值。
func (c *Client) ApplyRefund(ctx context.Context, modelID int, customerOrderID int64, backReason string) error {
	if modelID <= 0 || customerOrderID <= 0 {
		return errors.New("model_id/customer_order_id 必填")
	}
	if backReason == "" {
		return errors.New("退稿理由必填")
	}
	if c.isChaojimeijieV2() {
		return c.chaoRefund(ctx, modelID, customerOrderID, backReason)
	}
	if c.isKuaiyiboV2() {
		return ErrManualRefundRequired
	}
	_, err := c.post(ctx, pathApplyRefund, map[string]string{
		"customer_order_id": strconv.FormatInt(customerOrderID, 10),
		"customer_model_id": strconv.Itoa(modelID),
		"model_id":          strconv.Itoa(modelID),
		"back_reason":       backReason,
	})
	return err
}

// Rewrite 改稿:POST /api/companyOrder/getOrderRewrite。
//
// rewriteType:0=发起改稿留言, 1=同意改稿, 2=拒绝改稿。
func (c *Client) Rewrite(ctx context.Context, modelID int, orderID int64, message string, rewriteType int) error {
	if modelID <= 0 || orderID <= 0 {
		return errors.New("model_id/order_id 必填")
	}
	if message == "" {
		message = " "
	}
	if c.isChaojimeijieV2() {
		return errors.New("该平台不支持在线改稿，请联系管理员")
	}
	if c.isKuaiyiboV2() {
		return errors.New("快易播 API 3.0 未提供改稿接口，请联系平台人工处理")
	}
	_, err := c.post(ctx, pathOrderRewrite, map[string]string{
		"model_id": strconv.Itoa(modelID),
		"order_id": strconv.FormatInt(orderID, 10),
		"message":  message,
		"type":     strconv.Itoa(rewriteType),
	})
	return err
}

// WalletBalanceResult 余额查询结果(给前端的响应一律用数字,不要 ,string——否则前端按 number
// 处理时 .toFixed 会因收到字符串而报错;上游字符串值已在下方用 anyToFloat 解析成 float64)。
type WalletBalanceResult struct {
	Remaining float64 `json:"remaining"`
	Recharge  float64 `json:"recharge"`
	Consume   float64 `json:"consume"`
}

// WalletBalance 余额查询:POST /api/companyWallet/walletBalance。
func (c *Client) WalletBalance(ctx context.Context) (*WalletBalanceResult, error) {
	if c.isChaojimeijieV2() {
		var profile struct {
			Balance json.Number `json:"balance"`
		}
		if err := c.chaoRequest(ctx, http.MethodGet, "/profile", map[string]any{}, &profile); err != nil {
			return nil, err
		}
		balance, err := profile.Balance.Float64()
		if err != nil {
			return nil, errors.New("媒体广场余额数据无效")
		}
		return &WalletBalanceResult{Remaining: balance}, nil
	}
	if c.isKuaiyiboV2() {
		resp, err := c.kuaiyiboRequest(ctx, http.MethodGet, "/api/media/get_balance", url.Values{})
		if err != nil {
			return nil, err
		}
		return &WalletBalanceResult{Remaining: rawJSONFloat(resp.Balance)}, nil
	}
	resp, err := c.post(ctx, pathWalletBalance, map[string]string{})
	if err != nil {
		return nil, err
	}
	// remaining/recharge 上游以字符串返回,consume 可能是数字;用 map 兜底解析最稳。
	var m map[string]any
	if len(resp.Data) > 0 {
		_ = json.Unmarshal(resp.Data, &m)
	}
	return &WalletBalanceResult{
		Remaining: anyToFloat(m["remaining"]),
		Recharge:  anyToFloat(m["recharge"]),
		Consume:   anyToFloat(m["consume"]),
	}, nil
}

// ─── 小工具 ─────────────────────────────────────────────

// anyToStr 把 JSON 解出的任意值转字符串(数字去掉 .0 尾巴)。
func anyToStr(v any) string {
	switch t := v.(type) {
	case nil:
		return ""
	case string:
		return t
	case float64:
		if t == float64(int64(t)) {
			return strconv.FormatInt(int64(t), 10)
		}
		return strconv.FormatFloat(t, 'f', -1, 64)
	default:
		return fmt.Sprintf("%v", t)
	}
}

// anyToFloat 把任意值转 float64(支持字符串数字)。
func anyToFloat(v any) float64 {
	switch t := v.(type) {
	case float64:
		return t
	case string:
		f, _ := strconv.ParseFloat(t, 64)
		return f
	case int64:
		return float64(t)
	}
	return 0
}

// rawToString 把 data(可能是 JSON 字符串/数字/null)转成普通字符串。
func rawToString(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return s
	}
	return string(raw)
}
