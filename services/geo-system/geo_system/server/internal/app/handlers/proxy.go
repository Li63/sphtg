// proxy.go 代理池 admin handlers:导入 / 列表 / 测可用 / 启停 / 删除。
package handlers

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"github.com/yuanxujie/geo-system/internal/app/middleware"
	"github.com/yuanxujie/geo-system/internal/domain/proxy"
	"github.com/yuanxujie/geo-system/internal/pkg/jwt"
)

type ProxyHandler struct {
	Svc *proxy.Service
}

func requireProxySuperAdmin(c *gin.Context) bool {
	claims := middleware.MustClaims(c)
	if jwt.Role(claims.Role) == jwt.RoleSuperAdmin {
		return true
	}
	c.JSON(http.StatusForbidden, gin.H{"error": "only super_admin can manage proxy migrations"})
	return false
}

func parseProxyID(c *gin.Context) (int64, bool) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid proxy id"})
		return 0, false
	}
	return id, true
}

func writeProxyMigrationError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, gorm.ErrRecordNotFound):
		c.JSON(http.StatusNotFound, gin.H{"error": "proxy not found"})
	case errors.Is(err, proxy.ErrInvalidMigrationMode):
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
	default:
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
	}
}

// ListBindings GET /api/v1/admin/proxies/:id/bindings
func (h *ProxyHandler) ListBindings(c *gin.Context) {
	if !requireProxySuperAdmin(c) {
		return
	}
	id, ok := parseProxyID(c)
	if !ok {
		return
	}
	result, err := h.Svc.ListBindings(id)
	if err != nil {
		writeProxyMigrationError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

// PreviewMigrate POST /api/v1/admin/proxies/:id/migrate/preview
func (h *ProxyHandler) PreviewMigrate(c *gin.Context) {
	if !requireProxySuperAdmin(c) {
		return
	}
	id, ok := parseProxyID(c)
	if !ok {
		return
	}
	var req proxy.MigrationRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if !req.Valid() {
		c.JSON(http.StatusBadRequest, gin.H{"error": proxy.ErrInvalidMigrationMode.Error()})
		return
	}
	result, err := h.Svc.PreviewMigrate(id, req)
	if err != nil {
		writeProxyMigrationError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

// Migrate POST /api/v1/admin/proxies/:id/migrate
func (h *ProxyHandler) Migrate(c *gin.Context) {
	if !requireProxySuperAdmin(c) {
		return
	}
	id, ok := parseProxyID(c)
	if !ok {
		return
	}
	var req proxy.MigrationRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if !req.Valid() {
		c.JSON(http.StatusBadRequest, gin.H{"error": proxy.ErrInvalidMigrationMode.Error()})
		return
	}
	result, err := h.Svc.ExecuteMigrate(id, req)
	if err != nil {
		writeProxyMigrationError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

// Import POST /api/v1/admin/proxies/import
// body: {"text":"ip|port|user|pass|expire\n地区\n..."}
func (h *ProxyHandler) Import(c *gin.Context) {
	var req struct {
		Text string `json:"text" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	created, skipped, errs := h.Svc.ImportLines(req.Text)
	c.JSON(http.StatusOK, gin.H{"created": created, "skipped": skipped, "errors": errs})
}

// List GET /api/v1/admin/proxies
func (h *ProxyHandler) List(c *gin.Context) {
	rows, total, err := h.Svc.List(
		c.Query("keyword"),
		c.Query("status"),
		atoiDefault(c.Query("page"), 1),
		atoiDefault(c.Query("page_size"), 30),
	)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	summary, err := h.Svc.QuotaSummary()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": rows, "total": total, "summary": summary})
}

// CheckHealth POST /api/v1/admin/proxies/:id/check
func (h *ProxyHandler) CheckHealth(c *gin.Context) {
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	p, err := h.Svc.CheckHealth(c.Request.Context(), id)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, p)
}

// SetEnabled PATCH /api/v1/admin/proxies/:id/enabled
func (h *ProxyHandler) SetEnabled(c *gin.Context) {
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	var req struct {
		Enabled int8 `json:"enabled"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if err := h.Svc.SetEnabled(id, req.Enabled); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// UpdateExpiry PATCH /api/v1/admin/proxies/:id/expiry
// body: {"expires_at": "2026-12-31" | "2026-12-31 23:59:59" | "" | null}
func (h *ProxyHandler) UpdateExpiry(c *gin.Context) {
	if !requireProxySuperAdmin(c) {
		return
	}
	id, ok := parseProxyID(c)
	if !ok {
		return
	}
	var req struct {
		ExpiresAt *string `json:"expires_at"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	var parsed *time.Time
	if req.ExpiresAt != nil {
		raw := strings.TrimSpace(*req.ExpiresAt)
		if raw != "" {
			t, err := parseProxyExpiry(raw)
			if err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": "expires_at 格式无效，请使用 YYYY-MM-DD 或 YYYY-MM-DD HH:MM:SS"})
				return
			}
			parsed = &t
		}
	}
	updated, err := h.Svc.UpdateExpiry(id, parsed)
	if err != nil {
		writeProxyMigrationError(c, err)
		return
	}
	c.JSON(http.StatusOK, updated)
}

func parseProxyExpiry(raw string) (time.Time, error) {
	if len(raw) == len("2006-01-02") {
		if t, err := time.ParseInLocation("2006-01-02", raw, time.Local); err == nil {
			return time.Date(t.Year(), t.Month(), t.Day(), 23, 59, 59, 0, time.Local), nil
		}
	}
	if t, err := time.ParseInLocation("2006-01-02 15:04:05", raw, time.Local); err == nil {
		return t, nil
	}
	return time.Parse(time.RFC3339, raw)
}

// SetUsage PUT /api/v1/admin/proxies/:id/usage
// body: {period_start, period_end?, quota_gb, used_gb, note?}
func (h *ProxyHandler) SetUsage(c *gin.Context) {
	claims := middleware.MustClaims(c)
	if jwt.Role(claims.Role) != jwt.RoleSuperAdmin {
		c.JSON(http.StatusForbidden, gin.H{"error": "only super_admin can manage proxy usage"})
		return
	}
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid proxy id"})
		return
	}
	var req struct {
		PeriodStart string  `json:"period_start"`
		PeriodEnd   string  `json:"period_end"`
		QuotaGB     float64 `json:"quota_gb"`
		UsedGB      float64 `json:"used_gb"`
		Note        string  `json:"note"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	periodStart, err := time.Parse("2006-01-02", strings.TrimSpace(req.PeriodStart))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "period_start must be YYYY-MM-DD"})
		return
	}
	var periodEnd *time.Time
	if raw := strings.TrimSpace(req.PeriodEnd); raw != "" {
		parsed, parseErr := time.Parse("2006-01-02", raw)
		if parseErr != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "period_end must be YYYY-MM-DD"})
			return
		}
		periodEnd = &parsed
	}
	row, err := h.Svc.SetUsageSnapshot(id, periodStart, periodEnd, req.QuotaGB, req.UsedGB, req.Note, claims.UserID)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, proxy.QuotaDisplayForSnapshot(row))
}

// Delete DELETE /api/v1/admin/proxies/:id
func (h *ProxyHandler) Delete(c *gin.Context) {
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	if err := h.Svc.Delete(id); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}
