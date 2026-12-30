// admin_article.go 超管侧的「全部文章」管理 handler。
//
// 与 portal article.Handler 的区别:跨租户,无 tenant 过滤。
// 路由必须挂在 adminG 中间件下,只允许超管访问。
package handlers

import (
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"

	"github.com/yuanxujie/geo-system/internal/domain/article"
	"github.com/yuanxujie/geo-system/internal/domain/tenant"
)

type AdminArticleHandler struct {
	Articles *article.Service
	Tenants  *tenant.Service // 可为 nil
}

// adminArticleItem 加上 tenant_name 给前端展示。
type adminArticleItem struct {
	article.AdminListItem
	TenantName string `json:"tenant_name"`
}

func (h *AdminArticleHandler) attach(rows []article.AdminListItem) []adminArticleItem {
	out := make([]adminArticleItem, 0, len(rows))
	names := map[int64]string{}
	if h.Tenants != nil && len(rows) > 0 {
		ids := make([]int64, 0, len(rows))
		seen := map[int64]bool{}
		for _, r := range rows {
			if r.TenantID > 0 && !seen[r.TenantID] {
				seen[r.TenantID] = true
				ids = append(ids, r.TenantID)
			}
		}
		names, _ = h.Tenants.NamesByIDs(ids)
	}
	for _, r := range rows {
		out = append(out, adminArticleItem{
			AdminListItem: r,
			TenantName:    names[r.TenantID],
		})
	}
	return out
}

// List GET /api/v1/admin/articles
func (h *AdminArticleHandler) List(c *gin.Context) {
	opts := article.AdminListOpts{
		Status:   c.Query("status"),
		Keyword:  c.Query("keyword"),
		Page:     atoiDefault(c.Query("page"), 1),
		PageSize: atoiDefault(c.Query("page_size"), 30),
	}
	if t := c.Query("tenant_id"); t != "" {
		if v, err := strconv.ParseInt(t, 10, 64); err == nil {
			opts.TenantID = v
		}
	}
	if cat := c.Query("category_id"); cat != "" {
		if v, err := strconv.ParseInt(cat, 10, 64); err == nil {
			opts.CategoryID = v
		}
	}
	scope := parseOwnerScope(c)
	opts.AgentTenantID = scope.AgentTenantID
	opts.DirectOnly = scope.DirectOnly
	rows, total, err := h.Articles.AdminList(opts)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": h.attach(rows), "total": total, "owners": h.agentOwners(rows)})
}

// agentOwners 解析这批文章各自企业的「归属代理」,map[企业tenantID]AgentOwner(供超管代审识别归属)。
func (h *AdminArticleHandler) agentOwners(rows []article.AdminListItem) map[int64]tenant.AgentOwner {
	if h.Tenants == nil || len(rows) == 0 {
		return map[int64]tenant.AgentOwner{}
	}
	ids := make([]int64, 0, len(rows))
	seen := map[int64]bool{}
	for _, r := range rows {
		if r.TenantID > 0 && !seen[r.TenantID] {
			seen[r.TenantID] = true
			ids = append(ids, r.TenantID)
		}
	}
	owners, _ := h.Tenants.AgentOwnersByTenants(ids)
	return owners
}

// Get GET /api/v1/admin/articles/:id
func (h *AdminArticleHandler) Get(c *gin.Context) {
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	art, err := h.Articles.AdminGet(id)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "not found"})
		return
	}
	c.JSON(http.StatusOK, art)
}

// Delete DELETE /api/v1/admin/articles/:id
func (h *AdminArticleHandler) Delete(c *gin.Context) {
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	if err := h.Articles.AdminDelete(id); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}
