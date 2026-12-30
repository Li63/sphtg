// llmmodel.go 「企业选用 LLM 模型」相关 handlers。
//
// 平台在 api_providers(tenant_id=0 公共池)配置多个 LLM 模型;企业可在门户(公告按钮旁的模型
// 切换器)选用其一,选择落 organizations.llm_provider_id。所选模型被平台删/禁用时,LLM 选择层
// 自动回落平台默认池(见 apiprovider.SelectByID 失败回落)。仅作用于内容生成类 API(文章/标题/
// AI 客服等);AI 测评走浏览器抓真站,不受此影响。
//
// 节点:节点本地无 LLM 池,可选模型列表经联邦从中心拉(/api/v1/node/llm/models);企业选的是
// 中心 provider id,LLM 调用时透传给中心履约(密钥不下发)。
package handlers

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/yuanxujie/geo-system/internal/app/middleware"
	"github.com/yuanxujie/geo-system/internal/domain/apiprovider"
	"github.com/yuanxujie/geo-system/internal/domain/node"
	"github.com/yuanxujie/geo-system/internal/domain/tenant"
)

// ModelHandler 列可选模型 + 企业自助切换。
type ModelHandler struct {
	Providers *apiprovider.Service
	Tenants   *tenant.Service
	IsNode    bool
	Fed       *node.FedClient // 节点模式:可选模型列表从中心拉(节点本地无 LLM 池);可空
}

// ModelOption 下发给前端的可选模型(绝不含 api_key)。
type ModelOption struct {
	ID    int64  `json:"id"`
	Name  string `json:"name"`
	Model string `json:"model"`
}

// availableModels 返回平台可选 LLM 模型(中心:本地公共池;节点:经联邦拉中心池)。绝不含 key。
func (h *ModelHandler) availableModels(c *gin.Context) ([]ModelOption, error) {
	if h.IsNode && h.Fed != nil && h.Fed.Enabled() {
		var out struct {
			Items []ModelOption `json:"items"`
		}
		if err := h.Fed.PostAI(c.Request.Context(), "/api/v1/node/llm/models", map[string]any{}, &out); err != nil {
			return nil, err
		}
		return out.Items, nil
	}
	zero := int64(0)
	enabled := int8(1)
	ps, err := h.Providers.List(apiprovider.ListOpts{TenantID: &zero, Kind: apiprovider.KindLLM, Enabled: &enabled})
	if err != nil {
		return nil, err
	}
	out := make([]ModelOption, 0, len(ps))
	for _, p := range ps {
		out = append(out, ModelOption{ID: p.ID, Name: p.Name, Model: p.Model})
	}
	return out, nil
}

func containsModelID(opts []ModelOption, id int64) bool {
	for _, o := range opts {
		if o.ID == id {
			return true
		}
	}
	return false
}

// ListModels GET /api/v1/{portal,admin,agent}/llm-models — 列平台可选 LLM 模型(不含 key)。
// 三端共用:任何登录用户都可看可选模型列表(模型本身非机密,key 不下发)。
func (h *ModelHandler) ListModels(c *gin.Context) {
	opts, err := h.availableModels(c)
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": "获取可选模型失败"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": opts})
}

// PortalSetModel POST /api/v1/portal/llm-model — 企业自助切换选用的 LLM 模型。
// body: {"provider_id": <id>};0=用平台默认(按优先级自动)。
// 校验:0 或必须在可选列表内(防存入下线/非法 id;运行期另有回落兜底)。
func (h *ModelHandler) PortalSetModel(c *gin.Context) {
	cl := middleware.MustClaims(c)
	var req struct {
		ProviderID int64 `json:"provider_id"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if req.ProviderID != 0 {
		opts, err := h.availableModels(c)
		if err != nil {
			c.JSON(http.StatusBadGateway, gin.H{"error": "获取可选模型失败"})
			return
		}
		if !containsModelID(opts, req.ProviderID) {
			c.JSON(http.StatusBadRequest, gin.H{"error": "所选模型不可用,请刷新后重选"})
			return
		}
	}
	if err := h.Tenants.SetLLMProvider(cl.TenantID, req.ProviderID); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true, "provider_id": req.ProviderID})
}
