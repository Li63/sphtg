// articlerule.go 文章规则模板 portal handlers(备语料,内容五阶体系)。
package handlers

import (
	"encoding/json"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"

	"github.com/yuanxujie/geo-system/internal/app/middleware"
	"github.com/yuanxujie/geo-system/internal/domain/articlerule"
)

type ArticleRuleHandler struct {
	Svc *articlerule.Service
}

// List GET /api/v1/portal/article-rule-templates
// 返回 items + categories(内置五阶段 + 本企业自定义分类的合并字典,顺序即展示顺序),
// 前端选择器/管理页共用。
func (h *ArticleRuleHandler) List(c *gin.Context) {
	cl := middleware.MustClaims(c)
	rows, err := h.Svc.List(cl.TenantID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	cats, err := h.Svc.AllCategories(cl.TenantID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": rows, "categories": cats})
}

// ── 自定义分类 CRUD(0163):内置五阶段之外,企业自建分类 ──────────────────────

// CreateCategory POST /api/v1/portal/article-rule-categories
func (h *ArticleRuleHandler) CreateCategory(c *gin.Context) {
	cl := middleware.MustClaims(c)
	var req struct {
		Name string `json:"name" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请填写分类名称"})
		return
	}
	cat, err := h.Svc.CreateCategory(cl.TenantID, req.Name, cl.UserID)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"ok":       true,
		"category": gin.H{"key": articlerule.CustomCategoryKey(cat.ID), "label": cat.Name, "builtin": false, "id": cat.ID},
	})
}

// RenameCategory PUT /api/v1/portal/article-rule-categories/:id
func (h *ArticleRuleHandler) RenameCategory(c *gin.Context) {
	cl := middleware.MustClaims(c)
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	var req struct {
		Name string `json:"name" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请填写分类名称"})
		return
	}
	cat, err := h.Svc.RenameCategory(cl.TenantID, id, req.Name)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"ok":       true,
		"category": gin.H{"key": articlerule.CustomCategoryKey(cat.ID), "label": cat.Name, "builtin": false, "id": cat.ID},
	})
}

// DeleteCategory DELETE /api/v1/portal/article-rule-categories/:id
// 其下还有模板时后端拦截并给出计数提示(前端原样透出)。
func (h *ArticleRuleHandler) DeleteCategory(c *gin.Context) {
	cl := middleware.MustClaims(c)
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	if err := h.Svc.DeleteCategory(cl.TenantID, id); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// Create POST /api/v1/portal/article-rule-templates
// 常规入口是各生成页的「存为规则模板」:前端把当前表单值打包成 params 对象随请求提交。
func (h *ArticleRuleHandler) Create(c *gin.Context) {
	cl := middleware.MustClaims(c)
	var req struct {
		Name        string          `json:"name" binding:"required"`
		Category    string          `json:"category" binding:"required"`
		Description string          `json:"description"`
		Params      json.RawMessage `json:"params" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	t, err := h.Svc.Create(articlerule.CreateInput{
		TenantID:    cl.TenantID,
		Name:        req.Name,
		Category:    req.Category,
		Description: req.Description,
		Params:      req.Params,
		CreatedBy:   cl.UserID,
	})
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, t)
}

// Update PUT /api/v1/portal/article-rule-templates/:id
func (h *ArticleRuleHandler) Update(c *gin.Context) {
	cl := middleware.MustClaims(c)
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	var req struct {
		Name        *string         `json:"name"`
		Category    *string         `json:"category"`
		Description *string         `json:"description"`
		Params      json.RawMessage `json:"params"`
		Enabled     *int8           `json:"enabled"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	t, err := h.Svc.Update(articlerule.UpdateInput{
		ID:          id,
		TenantID:    cl.TenantID,
		Name:        req.Name,
		Category:    req.Category,
		Description: req.Description,
		Params:      req.Params,
		Enabled:     req.Enabled,
	})
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, t)
}

// Delete DELETE /api/v1/portal/article-rule-templates/:id
func (h *ArticleRuleHandler) Delete(c *gin.Context) {
	cl := middleware.MustClaims(c)
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	if err := h.Svc.Delete(cl.TenantID, id); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}
