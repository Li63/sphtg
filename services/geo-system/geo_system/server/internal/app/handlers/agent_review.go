// agent_review.go 代理审核:代理审其名下企业的「功能审核」项——自动任务模板 + 媒体广场投放订单。
//
// 规则:一切按 enterprise.parent_agent_id==代理 越权过滤(列表用子查询;单条/批量先校验归属)。
// 企业认证审核在 AgentHandler(ReviewCustomerCert)。超管仍可代审(走 admin 端点),其列表会显示「归属代理」。
package handlers

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/yuanxujie/geo-system/internal/app/middleware"
	"github.com/yuanxujie/geo-system/internal/domain/article"
	"github.com/yuanxujie/geo-system/internal/domain/automation"
	"github.com/yuanxujie/geo-system/internal/domain/meiti"
	"github.com/yuanxujie/geo-system/internal/domain/publish"
	"github.com/yuanxujie/geo-system/internal/domain/tenant"
)

type AgentReviewHandler struct {
	Tenants    *tenant.Service
	Automation *automation.Service
	Meiti      *meiti.Service
	Articles   *article.Service // 列表附文章标题,可空
	Scheduler  SchedulerReloader
}

func (h *AgentReviewHandler) notifyScheduler() {
	if h.Scheduler != nil {
		_ = h.Scheduler.Reload()
	}
}

// owns 校验某企业 tenant 归属当前代理(必须是 enterprise 且 parent_agent_id==代理)。
func (h *AgentReviewHandler) owns(agentTenantID, customerTenantID int64) bool {
	if customerTenantID <= 0 {
		return false
	}
	o, err := h.Tenants.Get(customerTenantID)
	return err == nil && o.OrgType == "enterprise" && o.ParentAgentID == agentTenantID
}

// ── 自动任务模板审核 ───────────────────────────────────────────────────────

// ListAutomation GET /api/v1/agent/review/automation-templates?review_status=pending
func (h *AgentReviewHandler) ListAutomation(c *gin.Context) {
	cl := middleware.MustClaims(c)
	rows, total, err := h.Automation.AdminListByAgent(
		cl.TenantID, c.Query("review_status"),
		atoiDefault(c.Query("page"), 1), atoiDefault(c.Query("page_size"), 20),
	)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	// toTemplateViews 屏蔽 provider_id/model_snapshot(白标:不泄露模型/provider)。
	// tenant_names:本批企业的展示名映射,供审核列表显示「企业名(ID)」。
	c.JSON(http.StatusOK, gin.H{
		"items":        toTemplateViews(rows, true),
		"total":        total,
		"tenant_names": tenantNamesForTemplates(h.Tenants, rows),
	})
}

// ReviewAutomation POST /api/v1/agent/review/automation-templates/:id/review
func (h *AgentReviewHandler) ReviewAutomation(c *gin.Context) {
	cl := middleware.MustClaims(c)
	id := parseID(c.Param("id"))
	t, err := h.Automation.AdminGet(id)
	if err != nil || !h.owns(cl.TenantID, t.TenantID) {
		c.JSON(http.StatusNotFound, gin.H{"error": "模板不存在"})
		return
	}
	var req struct {
		Decision string `json:"decision"`
		Note     string `json:"note"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if req.Decision != "approved" && req.Decision != "rejected" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "decision must be approved/rejected"})
		return
	}
	if err := h.Automation.Review(id, cl.UserID, req.Decision, req.Note); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	h.notifyScheduler()
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// BulkReviewAutomation POST /api/v1/agent/review/automation/batch
func (h *AgentReviewHandler) BulkReviewAutomation(c *gin.Context) {
	cl := middleware.MustClaims(c)
	var req struct {
		IDs      []int64 `json:"ids"`
		Decision string  `json:"decision"`
		Note     string  `json:"note"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || len(req.IDs) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "ids required"})
		return
	}
	n, err := h.Automation.BulkReviewByAgent(cl.TenantID, req.IDs, cl.UserID, req.Decision, req.Note)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	h.notifyScheduler()
	c.JSON(http.StatusOK, gin.H{"ok": true, "updated": n})
}

// ── 媒体广场投放订单审核 ───────────────────────────────────────────────────

// ListMediaOrders GET /api/v1/agent/review/media-square/orders?review_status=pending
func (h *AgentReviewHandler) ListMediaOrders(c *gin.Context) {
	cl := middleware.MustClaims(c)
	rows, total, err := h.Meiti.ListOrders(meiti.ListOrdersOpts{
		AgentTenantID: cl.TenantID,
		ReviewStatus:  c.Query("review_status"),
		Status:        c.Query("status"),
		Page:          atoiDefault(c.Query("page"), 1),
		PageSize:      atoiDefault(c.Query("page_size"), 20),
	})
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": h.attachTitlesMulti(rows), "total": total})
}

// attachTitlesMulti 跨多个企业取文章标题(代理列表横跨名下多企业);article id 为全局主键不会跨租户碰撞。
func (h *AgentReviewHandler) attachTitlesMulti(rows []publish.Record) []orderItem {
	out := make([]orderItem, 0, len(rows))
	titles := map[int64]string{}
	if h.Articles != nil {
		byTenant := map[int64][]int64{}
		for _, r := range rows {
			if r.ArticleID > 0 {
				byTenant[r.TenantID] = append(byTenant[r.TenantID], r.ArticleID)
			}
		}
		for tid, ids := range byTenant {
			m, _ := h.Articles.TitlesByIDs(tid, ids)
			for k, v := range m {
				titles[k] = v
			}
		}
	}
	for _, r := range rows {
		out = append(out, orderItem{Record: r, ArticleTitle: titles[r.ArticleID]})
	}
	return out
}

// ReviewMediaOrder POST /api/v1/agent/review/media-square/orders/:id/review
func (h *AgentReviewHandler) ReviewMediaOrder(c *gin.Context) {
	cl := middleware.MustClaims(c)
	id := parseID(c.Param("id"))
	tid, err := h.Meiti.OrderTenantID(id)
	if err != nil || !h.owns(cl.TenantID, tid) {
		c.JSON(http.StatusNotFound, gin.H{"error": "订单不存在"})
		return
	}
	var req struct {
		Decision string `json:"decision"`
		Note     string `json:"note"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	var rec any
	switch strings.ToLower(req.Decision) {
	case "approved":
		rec, err = h.Meiti.ApproveOrder(c.Request.Context(), cl.UserID, id, req.Note)
	case "rejected":
		rec, err = h.Meiti.RejectOrder(cl.UserID, id, req.Note)
	default:
		c.JSON(http.StatusBadRequest, gin.H{"error": "decision must be approved or rejected"})
		return
	}
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error(), "record": rec})
		return
	}
	c.JSON(http.StatusOK, rec)
}

// BatchReviewMediaOrders POST /api/v1/agent/review/media-square/batch
// 逐条审(有外部发稿/退款副作用),每条先校验归属;失败不阻断其余。
func (h *AgentReviewHandler) BatchReviewMediaOrders(c *gin.Context) {
	cl := middleware.MustClaims(c)
	var req struct {
		IDs      []int64 `json:"ids"`
		Decision string  `json:"decision"`
		Note     string  `json:"note"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || len(req.IDs) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "ids required"})
		return
	}
	decision := strings.ToLower(req.Decision)
	if decision != "approved" && decision != "rejected" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "decision must be approved or rejected"})
		return
	}
	type failItem struct {
		ID    int64  `json:"id"`
		Error string `json:"error"`
	}
	succeeded := 0
	failed := make([]failItem, 0)
	for _, id := range req.IDs {
		tid, err := h.Meiti.OrderTenantID(id)
		if err != nil || !h.owns(cl.TenantID, tid) {
			failed = append(failed, failItem{ID: id, Error: "无权操作或订单不存在"})
			continue
		}
		if decision == "approved" {
			_, err = h.Meiti.ApproveOrder(c.Request.Context(), cl.UserID, id, req.Note)
		} else {
			_, err = h.Meiti.RejectOrder(cl.UserID, id, req.Note)
		}
		if err != nil {
			failed = append(failed, failItem{ID: id, Error: err.Error()})
			continue
		}
		succeeded++
	}
	c.JSON(http.StatusOK, gin.H{"ok": true, "succeeded": succeeded, "failed": failed})
}

// PendingCounts GET /api/v1/agent/review/pending-counts — 待办/通知聚合(待审认证/投放/自动任务)。
func (h *AgentReviewHandler) PendingCounts(c *gin.Context) {
	cl := middleware.MustClaims(c)
	cert, _ := h.Tenants.CountPendingCertByAgent(cl.TenantID)
	auto, _ := h.Automation.CountPendingByAgent(cl.TenantID)
	media, _ := h.Meiti.CountPendingByAgent(cl.TenantID)
	c.JSON(http.StatusOK, gin.H{
		"cert":       cert,
		"automation": auto,
		"media":      media,
		"total":      cert + auto + media,
	})
}
