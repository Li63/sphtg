// audit.go 代理操作审计日志查询:代理看本代理、超管看全部(带归属代理名)。
package handlers

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/yuanxujie/geo-system/internal/app/middleware"
	"github.com/yuanxujie/geo-system/internal/domain/audit"
	"github.com/yuanxujie/geo-system/internal/domain/tenant"
)

type AuditHandler struct {
	Svc     *audit.Service
	Tenants *tenant.Service // 超管列表附「归属代理」名,可空
}

// AgentList GET /api/v1/agent/audit — 代理看本代理租户下的操作日志。
func (h *AuditHandler) AgentList(c *gin.Context) {
	cl := middleware.MustClaims(c)
	rows, total, err := h.Svc.List(audit.ListOpts{
		AgentTenantID: cl.TenantID,
		Page:          atoiDefault(c.Query("page"), 1),
		PageSize:      atoiDefault(c.Query("page_size"), 20),
	})
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": rows, "total": total})
}

// AdminList GET /api/v1/admin/audit — 超管看全部代理操作日志 + 归属代理名(map[agentTenantID]name)。
func (h *AuditHandler) AdminList(c *gin.Context) {
	rows, total, err := h.Svc.List(audit.ListOpts{
		Page:     atoiDefault(c.Query("page"), 1),
		PageSize: atoiDefault(c.Query("page_size"), 20),
	})
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	names := map[int64]string{}
	if h.Tenants != nil {
		ids := make([]int64, 0, len(rows))
		seen := make(map[int64]bool, len(rows))
		for _, r := range rows {
			if r.AgentTenantID > 0 && !seen[r.AgentTenantID] {
				seen[r.AgentTenantID] = true
				ids = append(ids, r.AgentTenantID)
			}
		}
		names, _ = h.Tenants.NamesByIDs(ids)
	}
	c.JSON(http.StatusOK, gin.H{"items": rows, "total": total, "agents": names})
}
