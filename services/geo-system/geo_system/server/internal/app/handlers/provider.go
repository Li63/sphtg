// provider.go 持有 LLM/embedding provider 的 CRUD handlers。
//
// 路由分布:
//
//	/api/v1/admin/providers   super_admin 维护平台默认池(tenant_id=0)
//	/api/v1/portal/providers  org_admin 维护本租户私有池
package handlers

import (
	"encoding/json"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"

	"github.com/yuanxujie/geo-system/internal/app/middleware"
	"github.com/yuanxujie/geo-system/internal/domain/apiprovider"
	"github.com/yuanxujie/geo-system/internal/pkg/jwt"
)

type ProviderHandler struct {
	Svc *apiprovider.Service
}

// SaveReq 新建/更新参数。
type SaveReq struct {
	ID          int64  `json:"id"`
	Kind        string `json:"kind" binding:"required"`
	Name        string `json:"name" binding:"required"`
	Driver      string `json:"driver" binding:"required"`
	BaseURL     string `json:"base_url"`
	PlainAPIKey string `json:"api_key"` // 编辑时留空 = 不修改
	Model       string `json:"model"`
	Enabled     int8   `json:"enabled"`
	Multimodal  int8   `json:"multimodal"` // 是否多模态模型(可看图,用于图片标注/智能选图);仅 kind=llm 有意义
	// CaptchaRecognition 是否用于「验证码识别」;仅多模态可选(非多模态时 Save 强制归 0)。仅 kind=llm 有意义
	CaptchaRecognition int8            `json:"captcha_recognition"`
	MaxTokens          int             `json:"max_tokens"` // 单次输出 token 上限;0=不限(用供应商默认)。仅 kind=llm 有意义
	Priority           int             `json:"priority"`
	Extra              json.RawMessage `json:"extra,omitempty"`
}

// AdminList GET /api/v1/admin/providers — super_admin 看 tenant_id=0 + 任意租户。
func (h *ProviderHandler) AdminList(c *gin.Context) {
	opts := apiprovider.ListOpts{
		Kind: c.Query("kind"),
	}
	if t := c.Query("tenant_id"); t != "" {
		if tid, err := strconv.ParseInt(t, 10, 64); err == nil {
			opts.TenantID = &tid
		}
	} else {
		// 默认看平台池
		zero := int64(0)
		opts.TenantID = &zero
	}
	rows, err := h.Svc.List(opts)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": rows})
}

// PortalList GET /api/v1/portal/providers — 当前租户私有池。
func (h *ProviderHandler) PortalList(c *gin.Context) {
	cl := middleware.MustClaims(c)
	tid := cl.TenantID
	rows, err := h.Svc.List(apiprovider.ListOpts{
		TenantID: &tid, Kind: c.Query("kind"),
	})
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": rows})
}

// AdminSave POST/PUT /api/v1/admin/providers — 默认 tenant_id=0 平台池;允许通过 ?tenant_id 维护具体租户。
func (h *ProviderHandler) AdminSave(c *gin.Context) {
	var req SaveReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	tid := int64(0)
	if t := c.Query("tenant_id"); t != "" {
		if v, err := strconv.ParseInt(t, 10, 64); err == nil {
			tid = v
		}
	}
	p, err := h.Svc.Save(apiprovider.SaveInput{
		ID: req.ID, TenantID: tid,
		Kind: req.Kind, Name: req.Name, Driver: req.Driver,
		BaseURL: req.BaseURL, PlainAPIKey: req.PlainAPIKey,
		Model: req.Model, Enabled: req.Enabled, Multimodal: req.Multimodal, CaptchaRecognition: req.CaptchaRecognition, MaxTokens: req.MaxTokens, Priority: req.Priority,
		Extra: req.Extra,
	})
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, p)
}

// PortalSave POST/PUT /api/v1/portal/providers — 强制锁到 caller 租户。org_admin 才行。
func (h *ProviderHandler) PortalSave(c *gin.Context) {
	cl := middleware.MustClaims(c)
	if jwt.Role(cl.Role) != jwt.RoleOrgAdmin {
		c.JSON(http.StatusForbidden, gin.H{"error": "only org_admin can manage providers"})
		return
	}
	var req SaveReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	p, err := h.Svc.Save(apiprovider.SaveInput{
		ID: req.ID, TenantID: cl.TenantID,
		Kind: req.Kind, Name: req.Name, Driver: req.Driver,
		BaseURL: req.BaseURL, PlainAPIKey: req.PlainAPIKey,
		Model: req.Model, Enabled: req.Enabled, Multimodal: req.Multimodal, CaptchaRecognition: req.CaptchaRecognition, MaxTokens: req.MaxTokens, Priority: req.Priority,
	})
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, p)
}

// Delete DELETE /api/v1/admin/providers/:id 与 /api/v1/portal/providers/:id 共用。
// 跨租户操作由路由分组的 Auth 中间件已经把关。
func (h *ProviderHandler) Delete(c *gin.Context) {
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	cl := middleware.MustClaims(c)

	// portal 角色不能跨租户删,这里加一层防御。
	if jwt.Role(cl.Role) != jwt.RoleSuperAdmin {
		p, err := h.Svc.Get(id)
		if err != nil {
			c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
			return
		}
		if p.TenantID != cl.TenantID {
			c.JSON(http.StatusForbidden, gin.H{"error": "cross-tenant delete forbidden"})
			return
		}
	}

	if err := h.Svc.Delete(id); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}
