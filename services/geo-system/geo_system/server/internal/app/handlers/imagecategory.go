// imagecategory.go 图库分类 portal handlers。
//
// 路由(在 app.go 装配):
//
//	GET    /api/v1/portal/image-categories         列表(含默认分类虚拟桶,带图片计数)
//	POST   /api/v1/portal/image-categories         新建
//	PUT    /api/v1/portal/image-categories/:id     更新(改名/描述/排序)
//	DELETE /api/v1/portal/image-categories/:id     删除(其下图片自动转移到默认分类)
//
// 约定:category_id=0 是「默认分类」虚拟桶 —— 不在表里建行,List 时固定置顶返回,
// 前端隐藏其删除/改名入口。存量图片天然归属默认分类。
package handlers

import (
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"

	"github.com/yuanxujie/geo-system/internal/app/middleware"
	"github.com/yuanxujie/geo-system/internal/domain/imagecategory"
	"github.com/yuanxujie/geo-system/internal/domain/media"
)

// ImageCategoryHandler 图库分类 portal handlers。
type ImageCategoryHandler struct {
	Svc   *imagecategory.Service
	Media *media.Service // 取每个分类的图片计数(含默认分类)
}

// categoryView 列表返回项:在分类记录基础上附「是否默认分类」「图片数」。
type categoryView struct {
	ID          int64  `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	SortOrder   int    `json:"sort_order"`
	IsDefault   bool   `json:"is_default"`
	ImageCount  int64  `json:"image_count"`
}

// defaultCategoryName 默认分类对外展示名(虚拟桶,固定文案,不可改名)。
const defaultCategoryName = "默认分类"

// List GET /api/v1/portal/image-categories
//
// 返回:默认分类(id=0)固定置顶 + 用户自定义分类(按 sort_order)。每项带图片计数。
func (h *ImageCategoryHandler) List(c *gin.Context) {
	cl := middleware.MustClaims(c)
	rows, err := h.Svc.List(cl.TenantID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	counts := map[int64]int64{}
	if h.Media != nil {
		if m, cerr := h.Media.CategoryCounts(cl.TenantID); cerr == nil {
			counts = m
		}
	}
	items := make([]categoryView, 0, len(rows)+1)
	// 默认分类虚拟桶置顶。
	items = append(items, categoryView{
		ID:         imagecategory.DefaultCategoryID,
		Name:       defaultCategoryName,
		IsDefault:  true,
		ImageCount: counts[imagecategory.DefaultCategoryID],
	})
	for _, r := range rows {
		items = append(items, categoryView{
			ID:          r.ID,
			Name:        r.Name,
			Description: r.Description,
			SortOrder:   r.SortOrder,
			ImageCount:  counts[r.ID],
		})
	}
	c.JSON(http.StatusOK, gin.H{"items": items})
}

// Create POST /api/v1/portal/image-categories
func (h *ImageCategoryHandler) Create(c *gin.Context) {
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
	cat := &imagecategory.Category{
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

// Update PUT /api/v1/portal/image-categories/:id
func (h *ImageCategoryHandler) Update(c *gin.Context) {
	cl := middleware.MustClaims(c)
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	if id <= imagecategory.DefaultCategoryID {
		c.JSON(http.StatusBadRequest, gin.H{"error": "默认分类不可编辑"})
		return
	}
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

// Delete DELETE /api/v1/portal/image-categories/:id
// 其下图片自动转移到默认分类(0)。默认分类不可删除(service 层兜底拒绝)。
func (h *ImageCategoryHandler) Delete(c *gin.Context) {
	cl := middleware.MustClaims(c)
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	if err := h.Svc.Delete(cl.TenantID, id); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}
