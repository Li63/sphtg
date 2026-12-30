// prompt_category.go 提示词模板·分类字典 handlers(迁移 0170)。
//
// 三作用域各挂一组同构路由(见 app.go):
//
//	/api/v1/admin/prompt-categories    平台作用域(独立节点上即节点代理本地库)
//	/api/v1/agent/prompt-categories    中心代理作用域(owner_agent_id=me)
//	/api/v1/portal/prompt-categories   企业作用域(tenant_id=me)
//
// 另有模板中心浏览页的分类筛选项(跨作用域,只看在用名称):
//
//	/api/v1/portal/prompts/marketplace-categories
//	/api/v1/agent/prompts/marketplace-categories
package handlers

import (
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"

	"github.com/yuanxujie/geo-system/internal/app/middleware"
	"github.com/yuanxujie/geo-system/internal/domain/prompt"
)

// ── 共用实现(作用域由各入口解析后传入) ─────────────────────────────────────

func (h *PromptHandler) listCategoriesIn(c *gin.Context, sc prompt.CatScope) {
	items, err := h.Svc.ListCategories(sc)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": items})
}

func (h *PromptHandler) createCategoryIn(c *gin.Context, sc prompt.CatScope) {
	cl := middleware.MustClaims(c)
	var req struct {
		Name string `json:"name" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "name required"})
		return
	}
	cat, err := h.Svc.CreateCategory(sc, req.Name, cl.UserID)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true, "category": cat})
}

func (h *PromptHandler) renameCategoryIn(c *gin.Context, sc prompt.CatScope) {
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	var req struct {
		Name string `json:"name" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "name required"})
		return
	}
	cat, err := h.Svc.RenameCategory(sc, id, req.Name)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true, "category": cat})
}

func (h *PromptHandler) deleteCategoryIn(c *gin.Context, sc prompt.CatScope) {
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	if err := h.Svc.DeleteCategory(sc, id); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// ── 作用域解析 ──────────────────────────────────────────────────────────────

func agentCatScope(c *gin.Context) prompt.CatScope {
	return prompt.AgentCatScope(middleware.MustClaims(c).TenantID) // 代理身份=其 org id(同 prompt_agent.go)
}

func portalCatScope(c *gin.Context) prompt.CatScope {
	return prompt.TenantCatScope(middleware.MustClaims(c).TenantID)
}

// ── 平台作用域(超管;节点上即节点代理) ──────────────────────────────────────

func (h *PromptHandler) AdminListCategories(c *gin.Context) {
	h.listCategoriesIn(c, prompt.PlatformCatScope())
}
func (h *PromptHandler) AdminCreateCategory(c *gin.Context) {
	h.createCategoryIn(c, prompt.PlatformCatScope())
}
func (h *PromptHandler) AdminRenameCategory(c *gin.Context) {
	h.renameCategoryIn(c, prompt.PlatformCatScope())
}
func (h *PromptHandler) AdminDeleteCategory(c *gin.Context) {
	h.deleteCategoryIn(c, prompt.PlatformCatScope())
}

// ── 中心代理作用域 ──────────────────────────────────────────────────────────

func (h *PromptHandler) AgentListCategories(c *gin.Context) { h.listCategoriesIn(c, agentCatScope(c)) }
func (h *PromptHandler) AgentCreateCategory(c *gin.Context) { h.createCategoryIn(c, agentCatScope(c)) }
func (h *PromptHandler) AgentRenameCategory(c *gin.Context) { h.renameCategoryIn(c, agentCatScope(c)) }
func (h *PromptHandler) AgentDeleteCategory(c *gin.Context) { h.deleteCategoryIn(c, agentCatScope(c)) }

// ── 企业作用域 ──────────────────────────────────────────────────────────────

func (h *PromptHandler) PortalListCategories(c *gin.Context) {
	h.listCategoriesIn(c, portalCatScope(c))
}
func (h *PromptHandler) PortalCreateCategory(c *gin.Context) {
	h.createCategoryIn(c, portalCatScope(c))
}
func (h *PromptHandler) PortalRenameCategory(c *gin.Context) {
	h.renameCategoryIn(c, portalCatScope(c))
}
func (h *PromptHandler) PortalDeleteCategory(c *gin.Context) {
	h.deleteCategoryIn(c, portalCatScope(c))
}

// ── 模板中心浏览页筛选项(跨作用域在用名称) ─────────────────────────────────

// PortalMarketplaceCategories GET /api/v1/portal/prompts/marketplace-categories
// 企业模板中心 = 平台模板 + 本企业所属代理的模板(与 PortalMarketplaceList 同归属范围)。
func (h *PromptHandler) PortalMarketplaceCategories(c *gin.Context) {
	cl := middleware.MustClaims(c)
	scope := h.marketplaceOwnerScope(cl.TenantID)
	if h.Svc.IsCenter() {
		scope = []int64{-1}
		if parent := h.Tenants.ParentAgentID(cl.TenantID); parent > 0 {
			scope = []int64{parent}
		}
	}
	names, err := h.Svc.MarketplaceCategoryNames(scope)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": names})
}

func (h *PromptHandler) PortalSharedCategories(c *gin.Context) {
	cl := middleware.MustClaims(c)
	if !h.Svc.IsCenter() || !h.Tenants.PlatformPromptsAllowed(cl.TenantID) {
		c.JSON(http.StatusOK, gin.H{"items": []string{}})
		return
	}
	names, err := h.Svc.MarketplaceCategoryNames([]int64{0})
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": names})
}

// AgentMarketplaceCategories GET /api/v1/agent/prompts/marketplace-categories
// 代理浏览的平台模板库(owner=0,与 AgentMarketplaceList 同范围)。
func (h *PromptHandler) AgentMarketplaceCategories(c *gin.Context) {
	names, err := h.Svc.MarketplaceCategoryNames([]int64{0})
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": names})
}
