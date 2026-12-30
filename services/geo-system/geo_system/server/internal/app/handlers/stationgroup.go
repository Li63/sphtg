package handlers

import (
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/yuanxujie/geo-system/internal/app/middleware"
	"github.com/yuanxujie/geo-system/internal/domain/stationgroup"
	"github.com/yuanxujie/geo-system/internal/domain/tenant"
)

// StationGroupHandler 站群账号配置 + 企业分配（管理级）。
// 双入口：超管(admin)管中心账号(central/0)，代理(agent)管自己账号(agent/tenantID)。
type StationGroupHandler struct {
	SG      *stationgroup.Service
	Tenants *tenant.Service
}

func sgScopeOwner(c *gin.Context, isAgent bool) (string, int64) {
	if isAgent {
		return stationgroup.ScopeAgent, middleware.MustClaims(c).TenantID
	}
	return stationgroup.ScopeCentral, 0
}

type sgSaveReq struct {
	ID      int64  `json:"id"`
	Name    string `json:"name"`
	BaseURL string `json:"base_url"`
	APIKey  string `json:"api_key"` // 明文；改账号时留空 = 不改
	Status  *int8  `json:"status"`
}

func (h *StationGroupHandler) saveFor(c *gin.Context, isAgent bool) {
	scope, owner := sgScopeOwner(c, isAgent)
	var req sgSaveReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "参数错误:" + err.Error()})
		return
	}
	acc, err := h.SG.Save(stationgroup.SaveInput{
		ID:         req.ID,
		OwnerScope: scope,
		OwnerID:    owner,
		Name:       req.Name,
		BaseURL:    req.BaseURL,
		PlainKey:   req.APIKey,
		Status:     req.Status,
	})
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"account": acc})
}

func (h *StationGroupHandler) listFor(c *gin.Context, isAgent bool) {
	scope, owner := sgScopeOwner(c, isAgent)
	rows, err := h.SG.List(scope, owner)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": rows})
}

func (h *StationGroupHandler) deleteFor(c *gin.Context, isAgent bool) {
	scope, owner := sgScopeOwner(c, isAgent)
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	if err := h.SG.Delete(id, scope, owner); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"deleted": id})
}

// pingFor 探活：解密 key 调 web_group /authz/ping，记录健康时间。
func (h *StationGroupHandler) pingFor(c *gin.Context, isAgent bool) {
	scope, owner := sgScopeOwner(c, isAgent)
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	acc, err := h.SG.GetOwned(id, scope, owner)
	if err != nil || acc == nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "账号不存在或无权访问"})
		return
	}
	cli, err := h.SG.ClientFor(acc)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "解密 api_key 失败:" + err.Error()})
		return
	}
	if err := cli.Ping(c.Request.Context()); err != nil {
		c.JSON(http.StatusOK, gin.H{"ok": false, "error": err.Error()})
		return
	}
	h.SG.MarkHealth(acc.ID, time.Now())
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// 双入口分发。
func (h *StationGroupHandler) AgentSave(c *gin.Context)   { h.saveFor(c, true) }
func (h *StationGroupHandler) AdminSave(c *gin.Context)   { h.saveFor(c, false) }
func (h *StationGroupHandler) AgentList(c *gin.Context)   { h.listFor(c, true) }
func (h *StationGroupHandler) AdminList(c *gin.Context)   { h.listFor(c, false) }
func (h *StationGroupHandler) AgentDelete(c *gin.Context) { h.deleteFor(c, true) }
func (h *StationGroupHandler) AdminDelete(c *gin.Context) { h.deleteFor(c, false) }
func (h *StationGroupHandler) AgentPing(c *gin.Context)   { h.pingFor(c, true) }
func (h *StationGroupHandler) AdminPing(c *gin.Context)   { h.pingFor(c, false) }

// ── P4：企业分配 + 开通子站(配额) ────────────────────────────────────────────

// checkTenantOwned 代理只能操作旗下企业;超管不限。返回 false 表示已写拒绝响应。
func (h *StationGroupHandler) checkTenantOwned(c *gin.Context, isAgent bool, tenantID int64) bool {
	if !isAgent {
		return true
	}
	if h.Tenants.ParentAgentID(tenantID) != middleware.MustClaims(c).TenantID {
		c.JSON(http.StatusForbidden, gin.H{"error": "该企业不在你名下"})
		return false
	}
	return true
}

type sgAssignReq struct {
	TenantID  int64 `json:"tenant_id"`
	AccountID int64 `json:"account_id"`
	Quota     int   `json:"quota"`
}

func (h *StationGroupHandler) assignFor(c *gin.Context, isAgent bool) {
	scope, owner := sgScopeOwner(c, isAgent)
	var req sgAssignReq
	if err := c.ShouldBindJSON(&req); err != nil || req.TenantID <= 0 || req.AccountID <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "tenant_id/account_id 必填"})
		return
	}
	if acc, err := h.SG.GetOwned(req.AccountID, scope, owner); err != nil || acc == nil || acc.Status != 1 {
		c.JSON(http.StatusForbidden, gin.H{"error": "无权使用该站群账号或账号已停用"})
		return
	}
	if !h.checkTenantOwned(c, isAgent, req.TenantID) {
		return
	}
	tenantName := ""
	if o, err := h.Tenants.Get(req.TenantID); err == nil && o != nil {
		tenantName = o.Name
	}
	if err := h.SG.AssignTenant(c.Request.Context(), req.TenantID, req.AccountID, req.Quota, middleware.MustClaims(c).UserID, tenantName); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

type sgProvisionReq struct {
	TenantID     int64    `json:"tenant_id"`
	AccountID    int64    `json:"account_id"`
	MasterDomain string   `json:"master_domain"`
	Schemes      []string `json:"schemes"`
	RegionIDs    []uint64 `json:"region_ids"`
	Count        int      `json:"count"`
}

func (h *StationGroupHandler) provisionFor(c *gin.Context, isAgent bool) {
	scope, owner := sgScopeOwner(c, isAgent)
	var req sgProvisionReq
	if err := c.ShouldBindJSON(&req); err != nil || req.TenantID <= 0 || req.AccountID <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "tenant_id/account_id 必填"})
		return
	}
	if acc, err := h.SG.GetOwned(req.AccountID, scope, owner); err != nil || acc == nil || acc.Status != 1 {
		c.JSON(http.StatusForbidden, gin.H{"error": "无权使用该站群账号或账号已停用"})
		return
	}
	if !h.checkTenantOwned(c, isAgent, req.TenantID) {
		return
	}
	resp, err := h.SG.ProvisionTenantSubsites(c.Request.Context(), req.TenantID, req.AccountID, stationgroup.ProvisionReq{
		MasterDomain: req.MasterDomain, Schemes: req.Schemes, RegionIDs: req.RegionIDs, Count: req.Count,
	})
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, resp)
}

func (h *StationGroupHandler) tenantSubsitesFor(c *gin.Context, isAgent bool) {
	tid, _ := strconv.ParseInt(c.Param("tid"), 10, 64)
	if !h.checkTenantOwned(c, isAgent, tid) {
		return
	}
	rows, err := h.SG.ListTenantSubsites(tid)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	assigns, err := h.SG.ListAssignsAnyByTenant(tid)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"subsites": rows, "assigns": assigns})
}

func (h *StationGroupHandler) AgentAssign(c *gin.Context)         { h.assignFor(c, true) }
func (h *StationGroupHandler) AdminAssign(c *gin.Context)         { h.assignFor(c, false) }
func (h *StationGroupHandler) AgentProvision(c *gin.Context)      { h.provisionFor(c, true) }
func (h *StationGroupHandler) AdminProvision(c *gin.Context)      { h.provisionFor(c, false) }
func (h *StationGroupHandler) AgentTenantSubsites(c *gin.Context) { h.tenantSubsitesFor(c, true) }
func (h *StationGroupHandler) AdminTenantSubsites(c *gin.Context) { h.tenantSubsitesFor(c, false) }

func (h *StationGroupHandler) regionsFor(c *gin.Context, isAgent bool) {
	scope, owner := sgScopeOwner(c, isAgent)
	accountID, err := strconv.ParseInt(c.Query("account_id"), 10, 64)
	if err != nil || accountID <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "account_id 必填"})
		return
	}
	acc, err := h.SG.GetOwned(accountID, scope, owner)
	if err != nil || acc == nil || acc.Status != 1 {
		c.JSON(http.StatusForbidden, gin.H{"error": "账号不存在、已停用或无权访问"})
		return
	}
	cli, err := h.SG.ClientFor(acc)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	rows, err := cli.Regions(c.Request.Context(), c.Query("keyword"), atoiDefault(c.Query("page"), 1), atoiDefault(c.Query("page_size"), 20))
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, rows)
}

func (h *StationGroupHandler) AgentRegions(c *gin.Context) { h.regionsFor(c, true) }
func (h *StationGroupHandler) AdminRegions(c *gin.Context) { h.regionsFor(c, false) }
