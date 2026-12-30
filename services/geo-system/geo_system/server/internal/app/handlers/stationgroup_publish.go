package handlers

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"

	"github.com/yuanxujie/geo-system/internal/app/middleware"
	"github.com/yuanxujie/geo-system/internal/domain/pricing"
	"github.com/yuanxujie/geo-system/internal/domain/stationgroup"
	"github.com/yuanxujie/geo-system/internal/domain/tenant"
)

// StationGroupPublishHandler 提供持久化任务 API；请求只建单，生成/计费/ingest 由 DB worker 执行。
type StationGroupPublishHandler struct {
	SG      *stationgroup.Service
	Tenants *tenant.Service
	Gate    func(tenantID int64) bool
}

type sgPublishReq struct {
	AccountID        int64    `json:"account_id"`
	SubsiteIDs       []uint64 `json:"subsite_ids"`
	Strategy         string   `json:"strategy"`
	PromptTemplateID int64    `json:"prompt_template_id"`
	Keyword          string   `json:"keyword"`
	Title            string   `json:"title"`
	WordCountRange   string   `json:"word_count_range"`
}

func (h *StationGroupPublishHandler) createTask(c *gin.Context, deprecated bool) {
	cl := middleware.MustClaims(c)
	if h.Gate != nil && !h.Gate(cl.TenantID) {
		c.JSON(http.StatusForbidden, gin.H{"error": "站群功能已关闭", "code": "station_group_disabled"})
		return
	}
	var req sgPublishReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "参数错误:" + err.Error()})
		return
	}
	idemKey := c.GetHeader("Idempotency-Key")
	task, reused, err := h.SG.CreatePublishTask(stationgroup.CreatePublishTaskInput{
		TenantID: cl.TenantID, IdempotencyKey: idemKey, AccountID: req.AccountID,
		SubsiteIDs: req.SubsiteIDs, Strategy: req.Strategy, PromptTemplateID: req.PromptTemplateID,
		Keyword: req.Keyword, Title: req.Title, WordCountRange: req.WordCountRange, CreatedBy: cl.UserID,
	})
	if err != nil {
		switch {
		case errors.Is(err, pricing.ErrInsufficientCredits), errors.Is(err, pricing.ErrCreditPreflight):
			writeCreditPreflightError(c, err)
		case errors.Is(err, stationgroup.ErrIdempotencyConflict):
			c.JSON(http.StatusConflict, gin.H{"error": err.Error(), "code": "idempotency_conflict"})
		default:
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		}
		return
	}
	if deprecated {
		c.Header("Deprecation", "true")
		c.Header("Sunset", "Wed, 31 Dec 2026 23:59:59 GMT")
		c.Header("Link", `</api/v1/portal/station-group/tasks>; rel="successor-version"`)
	}
	c.JSON(http.StatusAccepted, gin.H{"task": task, "reused": reused})
}

// CreateTask POST /portal/station-group/tasks。
func (h *StationGroupPublishHandler) CreateTask(c *gin.Context) { h.createTask(c, false) }

// Publish 旧同步端点仅转发建任务，永远返回202，不再执行请求内生成。
func (h *StationGroupPublishHandler) Publish(c *gin.Context) { h.createTask(c, true) }

func (h *StationGroupPublishHandler) ListTasks(c *gin.Context) {
	cl := middleware.MustClaims(c)
	if !h.ensureGate(c, cl.TenantID) {
		return
	}
	page, pageSize := stationGroupPagination(c)
	rows, total, err := h.SG.ListPublishTasks(stationgroup.PublishTaskListOpts{
		TenantID: cl.TenantID, Status: c.Query("status"), Page: page, PageSize: pageSize,
	})
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": rows, "total": total, "page": page, "page_size": pageSize})
}

func (h *StationGroupPublishHandler) GetTask(c *gin.Context) {
	cl := middleware.MustClaims(c)
	if !h.ensureGate(c, cl.TenantID) {
		return
	}
	taskID, ok := parseStationGroupID(c, "id")
	if !ok {
		return
	}
	page, pageSize := stationGroupPagination(c)
	task, items, total, err := h.SG.GetPublishTask(cl.TenantID, taskID, page, pageSize)
	if err != nil {
		writeStationGroupTaskError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"task": task, "items": items, "items_total": total, "page": page, "page_size": pageSize})
}

func (h *StationGroupPublishHandler) CancelTask(c *gin.Context) {
	cl := middleware.MustClaims(c)
	if !h.ensureGate(c, cl.TenantID) {
		return
	}
	taskID, ok := parseStationGroupID(c, "id")
	if !ok {
		return
	}
	if err := h.SG.CancelPublishTask(cl.TenantID, taskID); err != nil {
		writeStationGroupTaskError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

func (h *StationGroupPublishHandler) RetryTask(c *gin.Context) {
	h.retry(c, false)
}

func (h *StationGroupPublishHandler) RetryItem(c *gin.Context) {
	h.retry(c, true)
}

func (h *StationGroupPublishHandler) retry(c *gin.Context, single bool) {
	cl := middleware.MustClaims(c)
	if !h.ensureGate(c, cl.TenantID) {
		return
	}
	taskID, ok := parseStationGroupID(c, "id")
	if !ok {
		return
	}
	var err error
	if single {
		itemID, valid := parseStationGroupID(c, "itemID")
		if !valid {
			return
		}
		err = h.SG.RetryPublishItem(cl.TenantID, taskID, itemID)
	} else {
		err = h.SG.RetryPublishTask(cl.TenantID, taskID)
	}
	if err != nil {
		if errors.Is(err, pricing.ErrInsufficientCredits) || errors.Is(err, pricing.ErrCreditPreflight) {
			writeCreditPreflightError(c, err)
			return
		}
		writeStationGroupTaskError(c, err)
		return
	}
	c.JSON(http.StatusAccepted, gin.H{"ok": true})
}

func (h *StationGroupPublishHandler) Stats(c *gin.Context) {
	cl := middleware.MustClaims(c)
	if !h.ensureGate(c, cl.TenantID) {
		return
	}
	stats, err := h.SG.PublishStats(cl.TenantID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"task_stats": stats})
}

// PortalSubsites 企业端只返回启用的账号分配与子站镜像；闸关闭明确403。
func (h *StationGroupPublishHandler) PortalSubsites(c *gin.Context) {
	cl := middleware.MustClaims(c)
	if !h.ensureGate(c, cl.TenantID) {
		return
	}
	subs, err := h.SG.ListTenantSubsites(cl.TenantID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	assigns, err := h.SG.ListActiveAssignsByTenant(cl.TenantID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	accounts := make([]gin.H, 0, len(assigns))
	for _, a := range assigns {
		accounts = append(accounts, gin.H{"account_id": a.AccountID, "subsite_quota": a.SubsiteQuota})
	}
	c.JSON(http.StatusOK, gin.H{"subsites": subs, "accounts": accounts})
}

func (h *StationGroupPublishHandler) ensureGate(c *gin.Context, tenantID int64) bool {
	if h.Gate != nil && !h.Gate(tenantID) {
		c.JSON(http.StatusForbidden, gin.H{"error": "站群功能已关闭", "code": "station_group_disabled"})
		return false
	}
	return true
}

// Admin/Agent 诊断端点复用同一投影，agent 必须再次校验企业归属。
func (h *StationGroupPublishHandler) AdminTenantTasks(c *gin.Context) { h.tenantTasks(c, false) }
func (h *StationGroupPublishHandler) AgentTenantTasks(c *gin.Context) { h.tenantTasks(c, true) }
func (h *StationGroupPublishHandler) AdminTenantStats(c *gin.Context) { h.tenantStats(c, false) }
func (h *StationGroupPublishHandler) AgentTenantStats(c *gin.Context) { h.tenantStats(c, true) }

func (h *StationGroupPublishHandler) tenantTasks(c *gin.Context, agent bool) {
	tid, ok := h.diagnosticTenant(c, agent)
	if !ok {
		return
	}
	page, pageSize := stationGroupPagination(c)
	rows, total, err := h.SG.ListPublishTasks(stationgroup.PublishTaskListOpts{
		TenantID: tid, Status: c.Query("status"), Page: page, PageSize: pageSize,
	})
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": rows, "total": total, "page": page, "page_size": pageSize})
}

func (h *StationGroupPublishHandler) tenantStats(c *gin.Context, agent bool) {
	tid, ok := h.diagnosticTenant(c, agent)
	if !ok {
		return
	}
	stats, err := h.SG.PublishStats(tid)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"task_stats": stats})
}

func (h *StationGroupPublishHandler) diagnosticTenant(c *gin.Context, agent bool) (int64, bool) {
	tid, err := strconv.ParseInt(c.Param("tid"), 10, 64)
	if err != nil || tid <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "无效的企业ID"})
		return 0, false
	}
	if agent && (h.Tenants == nil || h.Tenants.ParentAgentID(tid) != middleware.MustClaims(c).TenantID) {
		c.JSON(http.StatusForbidden, gin.H{"error": "该企业不在你名下"})
		return 0, false
	}
	return tid, true
}

func stationGroupPagination(c *gin.Context) (int, int) {
	page, _ := strconv.Atoi(c.Query("page"))
	pageSize, _ := strconv.Atoi(c.Query("page_size"))
	if page < 1 {
		page = 1
	}
	if pageSize < 1 || pageSize > 100 {
		pageSize = 20
	}
	return page, pageSize
}

func parseStationGroupID(c *gin.Context, name string) (int64, bool) {
	id, err := strconv.ParseInt(c.Param(name), 10, 64)
	if err != nil || id <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "无效的ID"})
		return 0, false
	}
	return id, true
}

func writeStationGroupTaskError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, stationgroup.ErrTaskNotFound), errors.Is(err, stationgroup.ErrItemNotFound):
		c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
	case errors.Is(err, stationgroup.ErrTaskNotRetryable):
		c.JSON(http.StatusConflict, gin.H{"error": err.Error()})
	default:
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
	}
}
