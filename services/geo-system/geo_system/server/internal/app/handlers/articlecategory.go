// articlecategory.go 文章分类 portal handlers。
//
// 路由(在 app.go 装配):
//
//	GET    /api/v1/portal/article-categories         列表
//	POST   /api/v1/portal/article-categories         新建
//	PUT    /api/v1/portal/article-categories/:id     更新
//	DELETE /api/v1/portal/article-categories/:id     删除(自动把引用此分类的文章 category_id 置 0)
package handlers

import (
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"

	"github.com/yuanxujie/geo-system/internal/app/middleware"
	"github.com/yuanxujie/geo-system/internal/domain/articlecategory"
)

// ArticleCategoryHandler 文章分类 portal handlers。
type ArticleCategoryHandler struct {
	Svc *articlecategory.Service
}

// List GET /api/v1/portal/article-categories
func (h *ArticleCategoryHandler) List(c *gin.Context) {
	cl := middleware.MustClaims(c)
	rows, err := h.Svc.List(cl.TenantID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": rows})
}

// Create POST /api/v1/portal/article-categories
func (h *ArticleCategoryHandler) Create(c *gin.Context) {
	cl := middleware.MustClaims(c)
	var req struct {
		Name        string `json:"name" binding:"required"`
		Description string `json:"description"`
		SortOrder   int    `json:"sort_order"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	cat := &articlecategory.Category{
		TenantID:    cl.TenantID,
		Name:        req.Name,
		Description: req.Description,
		SortOrder:   req.SortOrder,
		CreatedBy:   cl.UserID,
	}
	if err := h.Svc.Create(cat); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, cat)
}

// Update PUT /api/v1/portal/article-categories/:id
func (h *ArticleCategoryHandler) Update(c *gin.Context) {
	cl := middleware.MustClaims(c)
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	var req map[string]any
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if err := h.Svc.Update(cl.TenantID, id, req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// Delete DELETE /api/v1/portal/article-categories/:id
func (h *ArticleCategoryHandler) Delete(c *gin.Context) {
	cl := middleware.MustClaims(c)
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	if err := h.Svc.Delete(cl.TenantID, id); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}
