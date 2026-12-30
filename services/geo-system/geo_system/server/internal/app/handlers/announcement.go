package handlers

import (
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/yuanxujie/geo-system/internal/app/middleware"
	"github.com/yuanxujie/geo-system/internal/domain/announcement"
	"github.com/yuanxujie/geo-system/internal/domain/node"
	"github.com/yuanxujie/geo-system/internal/domain/tenant"
)

// AnnouncementHandler 公告:超管/代理管理 + 客户/代理端展示(弹窗 + 公告中心)。
type AnnouncementHandler struct {
	Svc     *announcement.Service
	Tenants *tenant.Service // 解析 portal 客户的 parent_agent_id(直客 vs 代理客户)
	IsNode  bool            // 独立节点:超管公告受众强制 agent_customers(本地客户均挂本节点代理)
	Fed     *node.FedClient // 仅独立节点非 nil:经联邦从中心拉「node_agents 受众」公告在节点 admin 展示
}

// announcementInput 创建/编辑公告的请求体。
type announcementInput struct {
	Audience       string     `json:"audience"`
	Category       string     `json:"category"` // notice(默认)/ biz_school 商学院;创建时落库分类(归 normalizeAndValidate 规范化)
	PageKey        string     `json:"page_key"`
	Title          string     `json:"title"`
	Content        string     `json:"content"`
	Level          string     `json:"level"`
	PopupFrequency string     `json:"popup_frequency"`
	Pinned         int8       `json:"pinned"`
	Status         int8       `json:"status"`
	StartAt        *time.Time `json:"start_at"`
	EndAt          *time.Time `json:"end_at"`
}

func announcementIDParam(c *gin.Context) int64 {
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	return id
}

// ── 超管管理(/api/v1/admin/announcements)──────────────────────────────────

// AdminList GET ?audience=&page=&page_size=
func (h *AnnouncementHandler) AdminList(c *gin.Context) {
	rows, total, err := h.Svc.AdminList(c.Query("audience"), c.Query("category"), atoiDefault(c.Query("page"), 1), atoiDefault(c.Query("page_size"), 20))
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": rows, "total": total})
}

// AdminCreate POST  超管发布:受众限 direct_customers/agents/agent_customers/node_agents(own_customers 仅代理)。
func (h *AnnouncementHandler) AdminCreate(c *gin.Context) {
	var in announcementInput
	if err := c.ShouldBindJSON(&in); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "参数错误"})
		return
	}
	if in.Audience == announcement.AudienceOwnCustomers {
		c.JSON(http.StatusBadRequest, gin.H{"error": "own_customers 仅代理可发布"})
		return
	}
	// 独立节点:本地客户均挂本节点代理(parent_agent_id>0),只有 agent_customers 受众能触达;
	// 后端硬性收口,不依赖前端(评审 #9 纵深防御)。
	if h.IsNode {
		in.Audience = announcement.AudienceAgentCustomers
	}
	cl := middleware.MustClaims(c)
	a := &announcement.Announcement{
		AgentTenantID:  0,
		Audience:       in.Audience,
		Category:       in.Category,
		PageKey:        in.PageKey,
		Title:          in.Title,
		Content:        in.Content,
		Level:          in.Level,
		PopupFrequency: in.PopupFrequency,
		Pinned:         in.Pinned,
		Status:         in.Status,
		StartAt:        in.StartAt,
		EndAt:          in.EndAt,
		CreatedBy:      cl.UserID,
	}
	if err := h.Svc.Create(a); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"item": a})
}

// AdminUpdate PUT /:id
func (h *AnnouncementHandler) AdminUpdate(c *gin.Context) {
	var fields map[string]any
	if err := c.ShouldBindJSON(&fields); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "参数错误"})
		return
	}
	if err := h.Svc.Update(announcementIDParam(c), 0, fields); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// AdminDelete DELETE /:id
func (h *AnnouncementHandler) AdminDelete(c *gin.Context) {
	if err := h.Svc.Delete(announcementIDParam(c), 0); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// ── 批量操作(超管 ownerAgentID=0)─────────────────────────────────────────────

// bulkIDsInput 批量删除入参。
type bulkIDsInput struct {
	IDs []int64 `json:"ids"`
}

// AdminBulkDelete POST /announcements/batch-delete
func (h *AnnouncementHandler) AdminBulkDelete(c *gin.Context) {
	var in bulkIDsInput
	if err := c.ShouldBindJSON(&in); err != nil || len(in.IDs) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "ids required"})
		return
	}
	n, err := h.Svc.BulkDelete(in.IDs, 0)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true, "affected": n})
}

// AdminBulkStatus POST /announcements/batch-status  body:{ids, status}
func (h *AnnouncementHandler) AdminBulkStatus(c *gin.Context) {
	var in struct {
		IDs    []int64 `json:"ids"`
		Status int8    `json:"status"`
	}
	if err := c.ShouldBindJSON(&in); err != nil || len(in.IDs) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "ids required"})
		return
	}
	n, err := h.Svc.BulkSetStatus(in.IDs, 0, in.Status)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true, "affected": n})
}

// AdminBulkPinned POST /announcements/batch-pinned  body:{ids, pinned}
func (h *AnnouncementHandler) AdminBulkPinned(c *gin.Context) {
	var in struct {
		IDs    []int64 `json:"ids"`
		Pinned int8    `json:"pinned"`
	}
	if err := c.ShouldBindJSON(&in); err != nil || len(in.IDs) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "ids required"})
		return
	}
	n, err := h.Svc.BulkSetPinned(in.IDs, 0, in.Pinned)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true, "affected": n})
}

// ── 代理管理(/api/v1/agent/announcements)──────────────────────────────────

// AgentList GET  代理列出自己发布的公告。
func (h *AnnouncementHandler) AgentList(c *gin.Context) {
	cl := middleware.MustClaims(c)
	rows, total, err := h.Svc.AgentList(cl.TenantID, c.Query("category"), atoiDefault(c.Query("page"), 1), atoiDefault(c.Query("page_size"), 20))
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": rows, "total": total})
}

// AgentCreate POST  代理发布:受众强制 own_customers,归属强制本代理。
func (h *AnnouncementHandler) AgentCreate(c *gin.Context) {
	var in announcementInput
	if err := c.ShouldBindJSON(&in); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "参数错误"})
		return
	}
	cl := middleware.MustClaims(c)
	a := &announcement.Announcement{
		AgentTenantID:  cl.TenantID,
		Audience:       announcement.AudienceOwnCustomers,
		Category:       in.Category,
		PageKey:        in.PageKey,
		Title:          in.Title,
		Content:        in.Content,
		Level:          in.Level,
		PopupFrequency: in.PopupFrequency,
		Pinned:         in.Pinned,
		Status:         in.Status,
		StartAt:        in.StartAt,
		EndAt:          in.EndAt,
		CreatedBy:      cl.UserID,
	}
	if err := h.Svc.Create(a); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"item": a})
}

// AgentUpdate PUT /:id
func (h *AnnouncementHandler) AgentUpdate(c *gin.Context) {
	var fields map[string]any
	if err := c.ShouldBindJSON(&fields); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "参数错误"})
		return
	}
	cl := middleware.MustClaims(c)
	if err := h.Svc.Update(announcementIDParam(c), cl.TenantID, fields); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// AgentDelete DELETE /:id
func (h *AnnouncementHandler) AgentDelete(c *gin.Context) {
	cl := middleware.MustClaims(c)
	if err := h.Svc.Delete(announcementIDParam(c), cl.TenantID); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// ── 代理批量(ownerAgentID=本代理 tenantID)─────────────────────────────────────

// AgentBulkDelete POST /agent/announcements/batch-delete
func (h *AnnouncementHandler) AgentBulkDelete(c *gin.Context) {
	cl := middleware.MustClaims(c)
	var in bulkIDsInput
	if err := c.ShouldBindJSON(&in); err != nil || len(in.IDs) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "ids required"})
		return
	}
	n, err := h.Svc.BulkDelete(in.IDs, cl.TenantID)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true, "affected": n})
}

// AgentBulkStatus POST /agent/announcements/batch-status  body:{ids, status}
func (h *AnnouncementHandler) AgentBulkStatus(c *gin.Context) {
	cl := middleware.MustClaims(c)
	var in struct {
		IDs    []int64 `json:"ids"`
		Status int8    `json:"status"`
	}
	if err := c.ShouldBindJSON(&in); err != nil || len(in.IDs) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "ids required"})
		return
	}
	n, err := h.Svc.BulkSetStatus(in.IDs, cl.TenantID, in.Status)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true, "affected": n})
}

// AgentBulkPinned POST /agent/announcements/batch-pinned  body:{ids, pinned}
func (h *AnnouncementHandler) AgentBulkPinned(c *gin.Context) {
	cl := middleware.MustClaims(c)
	var in struct {
		IDs    []int64 `json:"ids"`
		Pinned int8    `json:"pinned"`
	}
	if err := c.ShouldBindJSON(&in); err != nil || len(in.IDs) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "ids required"})
		return
	}
	n, err := h.Svc.BulkSetPinned(in.IDs, cl.TenantID, in.Pinned)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true, "affected": n})
}

// AgentInbox GET  代理端展示:超管发给代理的公告 + 本代理用户的弹窗状态。
func (h *AnnouncementHandler) AgentInbox(c *gin.Context) {
	cl := middleware.MustClaims(c)
	rows, err := h.Svc.VisibleForAgent()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	views, err := h.Svc.AttachUserState(cl.UserID, rows)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": views})
}

// ── 独立部署节点代理公告通道(中心 ↔ 节点)──────────────────────────────────────

// NodeFeed GET /api/v1/node/announcements(nodeG,X-Node-License 鉴权)。
// 中心侧:返回「超管→独立部署节点代理(node_agents)」生效公告,供节点经联邦拉取后在 admin 端展示。
// node_agents 是全节点广播(agent_tenant_id=0),不按具体节点细分。
func (h *AnnouncementHandler) NodeFeed(c *gin.Context) {
	rows, err := h.Svc.VisibleForNodeAgents()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": rows})
}

// AdminCentralInbox GET /api/v1/admin/central-announcements。
// 节点侧:经联邦从中心拉「node_agents」公告,在节点 admin「公告管理」页只读展示;
// 非节点(Fed 未启用)返回空,前端据此隐藏该区块。拉取失败也回 200 空列表 + 软错误,不阻断页面。
func (h *AnnouncementHandler) AdminCentralInbox(c *gin.Context) {
	if h.Fed == nil || !h.Fed.Enabled() {
		c.JSON(http.StatusOK, gin.H{"items": []any{}})
		return
	}
	var body struct {
		Items []announcement.Announcement `json:"items"`
	}
	if err := h.Fed.FetchNodeAnnouncements(&body); err != nil {
		c.JSON(http.StatusOK, gin.H{"items": []any{}, "error": "拉取中心公告失败"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": body.Items})
}

// ── 客户端展示(/api/v1/portal/announcements)────────────────────────────────

// PortalInbox GET  客户端展示:按归属解析可见公告(已应用按页面覆盖)+ 弹窗状态。
func (h *AnnouncementHandler) PortalInbox(c *gin.Context) {
	cl := middleware.MustClaims(c)
	parentAgentID := h.resolveParentAgentID(cl.TenantID)
	rows, err := h.Svc.VisibleForCustomer(parentAgentID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	views, err := h.Svc.AttachUserState(cl.UserID, rows)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": views})
}

// PortalBizSchool GET /api/v1/portal/biz-school — 企业门户「商学院」栏目内容(R1)。
// 按归属解析可见的 category=biz_school 内容(同样应用按页面覆盖);不混进顶部铃铛 inbox。
func (h *AnnouncementHandler) PortalBizSchool(c *gin.Context) {
	cl := middleware.MustClaims(c)
	parentAgentID := h.resolveParentAgentID(cl.TenantID)
	rows, err := h.Svc.VisibleBizSchoolForCustomer(parentAgentID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	views, err := h.Svc.AttachUserState(cl.UserID, rows)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": views})
}

// resolveParentAgentID 解析企业客户归属代理 id(0=直属客户)。
func (h *AnnouncementHandler) resolveParentAgentID(tenantID int64) int64 {
	if h.Tenants == nil || tenantID <= 0 {
		return 0
	}
	org, err := h.Tenants.Get(tenantID)
	if err != nil || org == nil {
		return 0
	}
	return org.ParentAgentID
}

// ── 弹窗状态(三端共用,按当前用户写自己的状态)────────────────────────────────

// MarkPopped POST /:id/popped  记录一次弹窗(频率控制)。
func (h *AnnouncementHandler) MarkPopped(c *gin.Context) {
	cl := middleware.MustClaims(c)
	if err := h.Svc.MarkPopped(cl.UserID, announcementIDParam(c)); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// Dismiss POST /:id/dismiss  用户「不再提示」。
func (h *AnnouncementHandler) Dismiss(c *gin.Context) {
	cl := middleware.MustClaims(c)
	if err := h.Svc.Dismiss(cl.UserID, announcementIDParam(c)); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}
