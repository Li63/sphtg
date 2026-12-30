// knowledgecategory.go 知识库分类 portal handlers。
//
// 路由(在 app.go 装配):
//
//	GET    /api/v1/portal/knowledge-categories         列表(含默认分类虚拟桶,带知识条目计数)
//	POST   /api/v1/portal/knowledge-categories         新建
//	PUT    /api/v1/portal/knowledge-categories/:id     更新(改名/说明/排序)
//	DELETE /api/v1/portal/knowledge-categories/:id     删除(其下知识条目自动转移到默认分类)
//
// 约定:category_id=0 是「默认分类」虚拟桶 —— 不在表里建行,List 时固定置顶返回,
// 前端隐藏其删除/改名入口。存量知识条目天然归属默认分类。
package handlers

import (
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"

	"github.com/yuanxujie/geo-system/internal/app/errcode"
	"github.com/yuanxujie/geo-system/internal/app/middleware"
	"github.com/yuanxujie/geo-system/internal/domain/knowledgecategory"
)

// KnowledgeCategoryHandler 知识库分类 portal handlers。
type KnowledgeCategoryHandler struct {
	Svc *knowledgecategory.Service
}

// knowledgeCategoryView 列表返回项:在分类记录基础上附「是否默认分类」「知识条目数」。
type knowledgeCategoryView struct {
	ID          int64  `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	SortOrder   int    `json:"sort_order"`
	IsDefault   bool   `json:"is_default"`
	ItemCount   int64  `json:"item_count"`
}

// knowledgeDefaultCategoryName 默认分类对外展示名(虚拟桶,固定文案,不可改名)。
const knowledgeDefaultCategoryName = "默认分类"

// List GET /api/v1/portal/knowledge-categories
//
// 返回:默认分类(id=0)固定置顶 + 用户自定义分类(按 sort_order)。每项带知识条目计数。
func (h *KnowledgeCategoryHandler) List(c *gin.Context) {
	cl := middleware.MustClaims(c)
	rows, err := h.Svc.List(cl.TenantID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	counts := map[int64]int64{}
	if m, cerr := h.Svc.ItemCounts(cl.TenantID); cerr == nil {
		counts = m
	}
	items := make([]knowledgeCategoryView, 0, len(rows)+1)
	// 默认分类虚拟桶置顶。
	items = append(items, knowledgeCategoryView{
		ID:        knowledgecategory.DefaultCategoryID,
		Name:      knowledgeDefaultCategoryName,
		IsDefault: true,
		ItemCount: counts[knowledgecategory.DefaultCategoryID],
	})
	for _, r := range rows {
		items = append(items, knowledgeCategoryView{
			ID:          r.ID,
			Name:        r.Name,
			Description: r.Description,
			SortOrder:   r.SortOrder,
			ItemCount:   counts[r.ID],
		})
	}
	c.JSON(http.StatusOK, gin.H{"items": items})
}

// Create POST /api/v1/portal/knowledge-categories
func (h *KnowledgeCategoryHandler) Create(c *gin.Context) {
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
	cat := &knowledgecategory.Category{
		TenantID:    cl.TenantID,
		Name:        req.Name,
		Description: req.Description,
		SortOrder:   req.SortOrder,
		CreatedBy:   cl.UserID,
	}
	if err := h.Svc.Create(cat); err != nil {
		errcode.JSON(c, http.StatusBadRequest, err)
		return
	}
	c.JSON(http.StatusOK, cat)
}

// Update PUT /api/v1/portal/knowledge-categories/:id
func (h *KnowledgeCategoryHandler) Update(c *gin.Context) {
	cl := middleware.MustClaims(c)
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	if id <= knowledgecategory.DefaultCategoryID {
		c.JSON(http.StatusBadRequest, gin.H{"error": "默认分类不可编辑"})
		return
	}
	var req map[string]any
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if err := h.Svc.Update(cl.TenantID, id, req); err != nil {
		errcode.JSON(c, http.StatusBadRequest, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// Delete DELETE /api/v1/portal/knowledge-categories/:id
// 其下知识条目自动转移到默认分类(0)。默认分类不可删除(service 层兜底拒绝)。
func (h *KnowledgeCategoryHandler) Delete(c *gin.Context) {
	cl := middleware.MustClaims(c)
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	if err := h.Svc.Delete(cl.TenantID, id); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}
