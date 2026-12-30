package app

import (
	"context"
	"errors"

	"github.com/yuanxujie/geo-system/internal/domain/imagegen"
	domainllm "github.com/yuanxujie/geo-system/internal/domain/llm"
	"github.com/yuanxujie/geo-system/internal/domain/meiti"
	"github.com/yuanxujie/geo-system/internal/domain/node"
	infrallm "github.com/yuanxujie/geo-system/internal/infra/llm"
)

// centralAIProxy 节点模式:把 LLM / 图片生成调用代理到中心(中心用中心的 key + 平台池执行,
// 密钥永不下发到代理服务器)。实现 llm.CentralProxy 与 imagegen.CentralImageProxy,
// 由 app.go 在 node 模式下注入对应 service。
//
// 计费不在此:节点生成完成后照旧调 /node/credit/consume 扣中心算力(职责分离)。
type centralAIProxy struct{ fed *node.FedClient }

// ── llm.CentralProxy ──────────────────────────────────────────────────────────

func (p centralAIProxy) Completion(ctx context.Context, req domainllm.CentralChatReq) (*infrallm.ChatResponse, error) {
	var out infrallm.ChatResponse
	if err := p.fed.PostAI(ctx, "/api/v1/node/llm/complete", llmBody(req), &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (p centralAIProxy) StreamRaw(ctx context.Context, req domainllm.CentralChatReq, onPayload func(payload string)) error {
	return p.fed.LLMStream(ctx, llmBody(req), onPayload)
}

// llmBody 组装中心代理请求体(含计费 ref,供中心 serve-time 幂等强制扣费根治白嫖)。
// enc_template/template_vars 仅密文模板生成时非空:中心据此解密+插值后前置到 system message(防复刻)。
func llmBody(req domainllm.CentralChatReq) map[string]any {
	body := map[string]any{
		"messages":    req.Messages,
		"model":       req.Model,
		"provider_id": req.ProviderID, // 企业选定的中心 LLM 模型 id;中心据此 SelectByID 履约(0=中心默认池)
		"multimodal":  req.Multimodal, // true=看图任务,中心用多模态模型(忽略 provider_id)
		"temperature": req.Temperature,
		"max_tokens":  req.MaxTokens,
		"bill_action": req.BillAction,
		"bill_ref_id": req.BillRefID,
	}
	if req.EncTemplate != "" {
		body["enc_template"] = req.EncTemplate
		body["template_vars"] = req.TemplateVars
	}
	return body
}

// ── imagegen.CentralImageProxy ────────────────────────────────────────────────

func (p centralAIProxy) Generate(ctx context.Context, in imagegen.GenerateInput) (*imagegen.GenerateResult, error) {
	var out imagegen.GenerateResult
	body := map[string]any{
		"prompt":      in.Prompt,
		"size":        in.Size,
		"quality":     in.Quality,
		"refs":        in.Refs,
		"bill_action": in.BillAction,
		"bill_ref_id": in.BillRefID,
	}
	if err := p.fed.PostAI(ctx, "/api/v1/node/image/generate", body, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ── meiti.CentralMediaProxy(节点:媒体资源/底价实时拉中心,下单/状态经中心履约)──────

func (p centralAIProxy) ListProviders(ctx context.Context) ([]meiti.PublicView, error) {
	var out struct {
		Items []meiti.PublicView `json:"items"`
	}
	if err := p.fed.PostAI(ctx, "/api/v1/node/media/providers", map[string]any{}, &out); err != nil {
		return nil, err
	}
	return out.Items, nil
}

func (p centralAIProxy) ListResources(ctx context.Context, opts meiti.ListOpts) ([]meiti.Resource, int64, error) {
	var out struct {
		Items []meiti.Resource `json:"items"`
		Total int64            `json:"total"`
	}
	if err := p.fed.PostAI(ctx, "/api/v1/node/media/resources", opts, &out); err != nil {
		return nil, 0, err
	}
	return out.Items, out.Total, nil
}

func (p centralAIProxy) GetResource(ctx context.Context, providerID, id int64) (*meiti.Resource, error) {
	var out meiti.Resource
	if err := p.fed.PostAI(ctx, "/api/v1/node/media/resource", map[string]any{"provider_id": providerID, "id": id}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (p centralAIProxy) GetManyResources(ctx context.Context, providerID int64, modelID int, ids []int64) ([]meiti.Resource, error) {
	var out struct {
		Items []meiti.Resource `json:"items"`
	}
	if err := p.fed.PostAI(ctx, "/api/v1/node/media/resources-many", map[string]any{"provider_id": providerID, "model_id": modelID, "ids": ids}, &out); err != nil {
		return nil, err
	}
	return out.Items, nil
}

func (p centralAIProxy) Receive(ctx context.Context, in meiti.ReceiveInput) (*meiti.ReceiveResult, error) {
	var out meiti.ReceiveResult
	if err := p.fed.PostAI(ctx, "/api/v1/node/media/dispatch", in, &out); err != nil {
		return nil, mapCentralMediaErr(err)
	}
	return &out, nil
}

// mapCentralMediaErr 把中心联邦回传的「确定性业务拒单」(CentralError 带 Code)重建为 *meiti.APIError{Code},
// 使节点媒体投放的 isDefiniteRejection 命中 → markExternalFailed 立即退款(本地+中心双账本各冲销一次);
// 传输级/5xx 等不确定错误 Code 为空,原样透传 → 走 markExternalUncertain 保扣待对账(防先投后退误退)。
func mapCentralMediaErr(err error) error {
	var ce *node.CentralError
	if errors.As(err, &ce) && ce.Code != "" {
		return &meiti.APIError{Code: ce.Code, Message: ce.Message, HTTP: ce.Status}
	}
	return err
}

func (p centralAIProxy) GetOrderStatus(ctx context.Context, providerID int64, modelID int, orderID int64, externalOrderID string) (*meiti.OrderStatusResult, error) {
	var out meiti.OrderStatusResult
	if err := p.fed.PostAI(ctx, "/api/v1/node/media/order-status", map[string]any{"provider_id": providerID, "model_id": modelID, "order_id": orderID, "external_order_id": externalOrderID}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (p centralAIProxy) DistinctValues(ctx context.Context, providerID int64, modelID int, column string) ([]string, error) {
	var out struct {
		Values []string `json:"values"`
	}
	if err := p.fed.PostAI(ctx, "/api/v1/node/media/facets", map[string]any{"provider_id": providerID, "model_id": modelID, "column": column}, &out); err != nil {
		return nil, err
	}
	return out.Values, nil
}

func (p centralAIProxy) ApplyRefund(ctx context.Context, providerID int64, modelID int, orderID int64, reason string) error {
	return p.fed.PostAI(ctx, "/api/v1/node/media/refund",
		map[string]any{"provider_id": providerID, "model_id": modelID, "order_id": orderID, "reason": reason}, nil)
}

func (p centralAIProxy) Rewrite(ctx context.Context, providerID int64, modelID int, orderID int64, message string, rewriteType int) error {
	return p.fed.PostAI(ctx, "/api/v1/node/media/rewrite",
		map[string]any{"provider_id": providerID, "model_id": modelID, "order_id": orderID, "message": message, "rewrite_type": rewriteType}, nil)
}
