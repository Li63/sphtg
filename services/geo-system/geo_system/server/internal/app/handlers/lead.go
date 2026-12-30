// lead.go 留资 handlers(portal 管理 + 公开提交)。
//
// 路由(在 app.go 装配):
//
//	POST   /api/v1/public/sites/:slug/lead          公开:站点表单提交(无需登录,严格限流)
//	GET    /api/v1/portal/leads                     列表
//	GET    /api/v1/portal/leads/:id                 单查
//	PATCH  /api/v1/portal/leads/:id                 改状态 / 负责人 / 备注
//
// M9 才完整实现"公开提交"的频率限制 + 反垃圾 + webhook 转发,
// M1 只确保数据模型 + 路由 + 管理面 CRUD 走通。
package handlers

import (
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"

	"github.com/yuanxujie/geo-system/internal/app/middleware"
	"github.com/yuanxujie/geo-system/internal/domain/lead"
	"github.com/yuanxujie/geo-system/internal/domain/site"
)

// LeadHandler 留资 handler。
type LeadHandler struct {
	Svc  *lead.Service
	Site *site.Service // 公开提交时按 slug 反查站点
}

// PortalList GET /api/v1/portal/leads
func (h *LeadHandler) PortalList(c *gin.Context) {
	cl := middleware.MustClaims(c)
	opts := lead.ListOpts{
		TenantID: cl.TenantID,
		Status:   c.Query("status"),
		Source:   c.Query("source"),
		Keyword:  c.Query("keyword"),
		Page:     atoiDefault(c.Query("page"), 1),
		PageSize: atoiDefault(c.Query("page_size"), 20),
	}
	if s := c.Query("site_id"); s != "" {
		if v, err := strconv.ParseInt(s, 10, 64); err == nil {
			opts.SiteID = v
		}
	}
	rows, total, err := h.Svc.List(opts)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": rows, "total": total})
}

// PortalGet GET /api/v1/portal/leads/:id
func (h *LeadHandler) PortalGet(c *gin.Context) {
	cl := middleware.MustClaims(c)
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	l, err := h.Svc.Get(cl.TenantID, id)
	if err != nil {
		if lead.IsErrNotFound(err) {
			c.JSON(http.StatusNotFound, gin.H{"error": "lead not found"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, l)
}

// PortalUpdate PATCH /api/v1/portal/leads/:id
//
// 允许改:status / assignee_id / note。其它字段拒绝。
func (h *LeadHandler) PortalUpdate(c *gin.Context) {
	cl := middleware.MustClaims(c)
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	var req struct {
		Status     *string `json:"status"`
		AssigneeID *int64  `json:"assignee_id"`
		Note       *string `json:"note"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	updates := map[string]any{}
	if req.Status != nil {
		updates["status"] = *req.Status
	}
	if req.AssigneeID != nil {
		updates["assignee_id"] = *req.AssigneeID
	}
	if req.Note != nil {
		updates["note"] = *req.Note
	}
	if len(updates) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "no field to update"})
		return
	}
	if err := h.Svc.Update(cl.TenantID, id, updates); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// PublicSubmit POST /api/v1/public/sites/:slug/lead
//
// 公开入口,M1 仅做最小可用版本:
//   - 按 slug 查 site(只接受已发布站点)
//   - 写入 leads 表
//   - 暂未做频率限制 / 反垃圾,M9 补
func (h *LeadHandler) PublicSubmit(c *gin.Context) {
	slug := c.Param("slug")
	st, err := h.Site.GetSiteForPublic(slug)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "site not found or not published"})
		return
	}
	var req struct {
		Name      string `json:"name"`
		Phone     string `json:"phone"`
		Email     string `json:"email"`
		Message   string `json:"message"`
		GoalID    int64  `json:"goal_id"`
		PagePath  string `json:"page_path"`
		VisitorID string `json:"visitor_id"`
		// honeypot:正常用户看不到,机器人会填,后端检测到任何非空就拒
		Trap string `json:"_t"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if req.Trap != "" {
		// 反垃圾占位:静默 200,避免暴露 honeypot 机制
		c.JSON(http.StatusOK, gin.H{"ok": true})
		return
	}
	l := &lead.Lead{
		TenantID:    st.TenantID,
		SiteID:      st.ID,
		PagePath:    req.PagePath,
		GoalID:      req.GoalID,
		Source:      lead.SourceForm,
		Name:        req.Name,
		Phone:       req.Phone,
		Email:       req.Email,
		Message:     req.Message,
		VisitorID:   req.VisitorID,
		SourceIP:    c.ClientIP(),
		UserAgent:   c.Request.UserAgent(),
		Referer:     c.Request.Referer(),
		UTMSource:   c.Query("utm_source"),
		UTMMedium:   c.Query("utm_medium"),
		UTMCampaign: c.Query("utm_campaign"),
	}
	if err := h.Svc.Create(l); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true, "id": l.ID})
}
