// agent_article.go 中心代理「旗下客户全部文章」只读查看(列表 + 正文预览)。
//
// 与超管 AdminArticleHandler 的区别:一切按 enterprise.parent_agent_id==代理 收口
// (列表用 AdminList 的 AgentTenantID 过滤;单篇预览先校验归属)。代理只读——不提供
// 编辑/删除入口,避免代理越权改动客户内容。
package handlers

import (
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"

	"github.com/yuanxujie/geo-system/internal/app/middleware"
	"github.com/yuanxujie/geo-system/internal/domain/article"
	"github.com/yuanxujie/geo-system/internal/domain/tenant"
)

// articlePreviewer 只读渲染将展示的正文(由 meiti.Service 实现)。
// 抽成接口避免本 handler 直接耦合 meiti 包(与 SchedulerReloader 同思路)。
type articlePreviewer interface {
	PreviewArticleForReview(articleID int64) (title, contentHTML string, wordCount int, err error)
}

// AgentArticleHandler 代理端文章只读查看。
type AgentArticleHandler struct {
	Articles *article.Service
	Tenants  *tenant.Service
	Preview  articlePreviewer
}

// agentArticleItem 列表项附企业名(前端展示「企业名(ID)」)。
type agentArticleItem struct {
	article.AdminListItem
	TenantName string `json:"tenant_name"`
}

// List GET /api/v1/agent/articles —— 仅本代理名下企业的文章(精简视图,不含正文)。
func (h *AgentArticleHandler) List(c *gin.Context) {
	cl := middleware.MustClaims(c)
	opts := article.AdminListOpts{
		AgentTenantID: cl.TenantID, // 收口:只列 parent_agent_id==本代理 的企业文章
		Status:        c.Query("status"),
		Keyword:       c.Query("keyword"),
		Page:          atoiDefault(c.Query("page"), 1),
		PageSize:      atoiDefault(c.Query("page_size"), 30),
	}
	if cat := c.Query("category_id"); cat != "" {
		if v, err := strconv.ParseInt(cat, 10, 64); err == nil {
			opts.CategoryID = v
		}
	}
	rows, total, err := h.Articles.AdminList(opts)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": h.attach(rows), "total": total})
}

// attach 批量补企业展示名(display_name 优先)。
func (h *AgentArticleHandler) attach(rows []article.AdminListItem) []agentArticleItem {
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
	out := make([]agentArticleItem, 0, len(rows))
	for _, r := range rows {
		out = append(out, agentArticleItem{AdminListItem: r, TenantName: names[r.TenantID]})
	}
	return out
}

// owns 校验文章所属企业归属当前代理(enterprise 且 parent_agent_id==代理)。
func (h *AgentArticleHandler) owns(agentTenantID, customerTenantID int64) bool {
	if customerTenantID <= 0 || h.Tenants == nil {
		return false
	}
	o, err := h.Tenants.Get(customerTenantID)
	return err == nil && o != nil && o.OrgType == "enterprise" && o.ParentAgentID == agentTenantID
}

// PreviewContent GET /api/v1/agent/articles/:id/preview —— 越权校验后只读渲染正文。
// 返回 {article_id, title, content_html, word_count},与超管/媒体广场预览同构,前端复用同一组件。
func (h *AgentArticleHandler) PreviewContent(c *gin.Context) {
	cl := middleware.MustClaims(c)
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	if id <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "无效的文章 ID"})
		return
	}
	// 先取文章定位其所属企业,确认归属本代理后才渲染(防按 id 越权预览他人文章)。
	art, err := h.Articles.AdminGet(id)
	if err != nil || !h.owns(cl.TenantID, art.TenantID) {
		c.JSON(http.StatusNotFound, gin.H{"error": "文章不存在"})
		return
	}
	if h.Preview == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "预览服务未就绪"})
		return
	}
	title, contentHTML, words, err := h.Preview.PreviewArticleForReview(id)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "文章不存在或渲染失败"})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"article_id":   id,
		"title":        title,
		"content_html": contentHTML,
		"word_count":   words,
	})
}
