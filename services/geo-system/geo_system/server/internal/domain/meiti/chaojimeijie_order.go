package meiti

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/yuanxujie/geo-system/internal/pkg/safehttp"
)

func (c *Client) chaoReceive(ctx context.Context, in ReceiveInput) (*ReceiveResult, error) {
	prefix, err := chaoPrefix(in.ModelID)
	if err != nil {
		return nil, err
	}
	content := strings.TrimSpace(in.ContentURL)
	preview, err := url.Parse(content)
	if err != nil || preview.User != nil || safehttp.ValidateURL(preview.Scheme+"://"+preview.Host, safehttp.Options{}) != nil {
		return nil, &APIError{Code: "invalid_input", Message: "请配置有效的公网稿件预览地址"}
	}
	title := strings.TrimSpace(in.Prop["biaoti"])
	if title == "" || utf8.RuneCountInString(title) > 200 || utf8.RuneCountInString(in.Remark) > 500 || utf8.RuneCountInString(in.Owner) > 100 {
		return nil, &APIError{Code: "invalid_input", Message: "标题须为 1 至 200 字，备注最多 500 字，所属客户最多 100 字"}
	}
	params := map[string]any{
		"sn": strconv.FormatInt(in.CustomerOrderID, 10), "resource_id": in.ResourceID,
		"title": title, "content": content,
	}
	if in.Remark != "" {
		params["remark"] = in.Remark
	}
	if in.Owner != "" {
		params["owner"] = in.Owner
	}
	if in.ModelID == ModelWeMedia {
		params["publish_form"], params["publish_type"], params["account_rule"] = 2, 1, 3
	}
	var receipt struct {
		PartnerSN string `json:"partner_sn"`
	}
	if err := c.chaoRequest(ctx, http.MethodPost, prefix+"/order", params, &receipt); err != nil {
		return nil, err
	}
	if strings.TrimSpace(receipt.PartnerSN) == "" {
		return nil, errors.New("媒体广场响应缺少订单号")
	}
	return &ReceiveResult{ResourceOrderID: receipt.PartnerSN, ResourceOrderNum: receipt.PartnerSN}, nil
}

type chaoOrder struct {
	SN       string `json:"sn"`
	URL      string `json:"url"`
	Status   int    `json:"status"`
	Feedback struct {
		Reason string `json:"reason"`
	} `json:"feedback"`
}

func (c *Client) chaoQueryOrder(ctx context.Context, modelID int, orderID int64) (*chaoOrder, error) {
	prefix, err := chaoPrefix(modelID)
	if err != nil {
		return nil, err
	}
	sn := strconv.FormatInt(orderID, 10)
	var orders []chaoOrder
	if err := c.chaoRequest(ctx, http.MethodGet, prefix+"/order/query", map[string]any{"sn": []string{sn}}, &orders); err != nil {
		return nil, err
	}
	for _, order := range orders {
		if order.SN == sn {
			return &order, nil
		}
	}
	return nil, errors.New("媒体广场未找到匹配订单")
}

func (order chaoOrder) result() (*OrderStatusResult, error) {
	var result OrderStatusResult
	switch order.Status {
	case 1:
		result.Status = ExtPending
	case 3, 10:
		result.Status = ExtArranged
	case 4, 11, 12:
		result.Status, result.Detail = ExtPublished, safeExternalURL(order.URL)
	case 2, 5, 7, 9:
		result.Status, result.Detail = ExtRejected, sanitizeChaoText(order.Feedback.Reason)
	case 6:
		result.Status = ExtRefunding
	case 8:
		result.Status, result.Detail = ExtArranged, sanitizeChaoText(order.Feedback.Reason)
	default:
		return nil, errors.New("媒体广场订单状态未知")
	}
	return &result, nil
}

func (c *Client) chaoRefund(ctx context.Context, modelID int, orderID int64, reason string) error {
	if strings.TrimSpace(reason) == "" {
		return errors.New("退稿理由必填")
	}
	order, err := c.chaoQueryOrder(ctx, modelID, orderID)
	if err != nil {
		return err
	}
	var action string
	switch order.Status {
	case 1:
		action = "/order/cancel"
	case 3:
		action = "/order/apply-refund"
	default:
		return errors.New("当前状态无法退稿，仅待处理订单可取消、发布中订单可申请退款")
	}
	prefix, _ := chaoPrefix(modelID)
	return c.chaoRequest(ctx, http.MethodPost, prefix+action, map[string]any{"sn": order.SN, "reason": reason}, nil)
}
