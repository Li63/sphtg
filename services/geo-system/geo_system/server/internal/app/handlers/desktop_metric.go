package handlers

import (
	"errors"
	"io"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"

	"github.com/yuanxujie/geo-system/internal/app/middleware"
	"github.com/yuanxujie/geo-system/internal/domain/desktoplogin"
	"github.com/yuanxujie/geo-system/internal/domain/metric"
)

func desktopMetricError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, metric.ErrDesktopInput):
		desktopError(c, http.StatusBadRequest, "invalid_request", metric.ErrDesktopInput.Error())
	case errors.Is(err, metric.ErrDesktopLeaseLost):
		desktopError(c, http.StatusConflict, "lease_lost", metric.ErrDesktopLeaseLost.Error())
	case errors.Is(err, metric.ErrDesktopCredential):
		desktopError(c, http.StatusConflict, "credential_unavailable", metric.ErrDesktopCredential.Error())
	default:
		desktopError(c, http.StatusInternalServerError, "metric_failed", "桌面测评操作失败")
	}
}

func (h *DesktopLoginHandler) ClaimMetricQuery(c *gin.Context) {
	actor := middleware.MustDesktopActor(c)
	var req struct {
		Revision  string   `json:"executor_revision"`
		Platforms []string `json:"supported_platforms"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		desktopMetricError(c, metric.ErrDesktopInput)
		return
	}
	if req.Revision == "" {
		req.Revision = actor.ClientVersion
	}
	var claim *metric.DesktopQueryClaim
	var err error
	switch actor.Role {
	case desktoplogin.RoleOrgAdmin:
		claim, err = h.Metric.ClaimDesktopQuery(c.Request.Context(), actor.TenantID, actor.DeviceID, req.Revision, req.Platforms)
	case desktoplogin.RoleOrgUser:
		claim, err = h.Metric.ClaimMemberDesktopQuery(c.Request.Context(), actor.TenantID, actor.UserID, actor.DeviceID, req.Revision, req.Platforms)
	default:
		desktopError(c, http.StatusForbidden, "role_mismatch", "当前账号不是企业用户")
		return
	}
	if err != nil {
		desktopMetricError(c, err)
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, gin.H{"query": claim})
}

func desktopMetricQueryID(c *gin.Context, input any) (int64, bool) {
	queryID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || queryID <= 0 || (input != nil && c.ShouldBindJSON(input) != nil) {
		desktopMetricError(c, metric.ErrDesktopInput)
		return 0, false
	}
	return queryID, true
}

func (h *DesktopLoginHandler) RenewMetricLease(c *gin.Context) {
	actor := middleware.MustDesktopActor(c)
	var req struct {
		LeaseID string `json:"lease_id"`
	}
	queryID, ok := desktopMetricQueryID(c, &req)
	if !ok {
		return
	}
	cancelled, expiresAt, err := h.Metric.RenewDesktopLease(c.Request.Context(), actor.TenantID, actor.DeviceID, queryID, req.LeaseID)
	if err != nil {
		desktopMetricError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"cancelled": cancelled, "lease_expires_at": expiresAt})
}

func (h *DesktopLoginHandler) UploadMetricScreenshot(c *gin.Context) {
	actor := middleware.MustDesktopActor(c)
	queryID, ok := desktopMetricQueryID(c, nil)
	if !ok {
		return
	}
	var req struct {
		LeaseID string `json:"lease_id"`
		PNG     []byte `json:"png_base64"`
	}
	var err error
	if c.ContentType() == "image/png" {
		req.LeaseID = c.Query("lease_id")
		req.PNG, err = io.ReadAll(io.LimitReader(c.Request.Body, metric.DesktopScreenshotMaxBytes+1))
	} else {
		err = c.ShouldBindJSON(&req)
	}
	if err != nil {
		desktopMetricError(c, metric.ErrDesktopInput)
		return
	}
	path, err := h.Metric.SaveDesktopQueryScreenshot(c.Request.Context(), actor.TenantID, actor.DeviceID, queryID, req.LeaseID, req.PNG)
	if err != nil {
		desktopMetricError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"screenshot_path": path})
}

func (h *DesktopLoginHandler) CompleteMetricQuery(c *gin.Context) {
	actor := middleware.MustDesktopActor(c)
	var req metric.DesktopQueryCompleteInput
	queryID, ok := desktopMetricQueryID(c, &req)
	if !ok {
		return
	}
	status, err := h.Metric.CompleteDesktopQuery(c.Request.Context(), actor.TenantID, actor.DeviceID, queryID, req)
	if err != nil {
		desktopMetricError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"task_status": status})
}

func (h *DesktopLoginHandler) ReleaseMetricQuery(c *gin.Context) {
	actor := middleware.MustDesktopActor(c)
	var req struct {
		LeaseID string `json:"lease_id"`
		Reason  string `json:"reason"`
	}
	queryID, ok := desktopMetricQueryID(c, &req)
	if !ok {
		return
	}
	if err := h.Metric.ReleaseDesktopQuery(c.Request.Context(), actor.TenantID, actor.DeviceID, queryID, req.LeaseID, req.Reason); err != nil {
		desktopMetricError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}
