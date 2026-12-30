package handlers

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/yuanxujie/geo-system/internal/app/middleware"
	"github.com/yuanxujie/geo-system/internal/domain/selfmedia"
)

// These routes are mounted under the existing admin authentication group.
// They never perform a publish, claim, retry, or production queue mutation.
func (h *SelfMediaHandler) AdminListDesktopAcceptance(c *gin.Context) {
	items := make([]selfmedia.DesktopAcceptance, 0, len(selfmedia.AllCodes()))
	for _, code := range selfmedia.AllCodes() {
		state, err := h.Svc.DesktopAcceptance(code)
		if err != nil {
			c.JSON(http.StatusServiceUnavailable, gin.H{"code": "desktop_acceptance_unavailable", "error": "桌面平台验收状态暂时无法读取"})
			return
		}
		items = append(items, state)
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, gin.H{"items": items})
}

func (h *SelfMediaHandler) AdminDesktopAcceptanceHistory(c *gin.Context) {
	code := strings.TrimSpace(c.Param("code"))
	if !selfmedia.DesktopPublishSupported(code) {
		c.JSON(http.StatusNotFound, gin.H{"error": "未知平台"})
		return
	}
	items, err := h.Svc.DesktopAcceptanceHistory(code)
	if err != nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"code": "desktop_acceptance_unavailable", "error": "验收历史暂时无法读取"})
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, gin.H{"items": items})
}

func (h *SelfMediaHandler) AdminSetDesktopAcceptance(c *gin.Context) {
	code := strings.TrimSpace(c.Param("code"))
	var req struct {
		Status                  string `json:"status" binding:"required"`
		MinimumExecutorRevision string `json:"minimum_executor_revision"`
		EvidenceURL             string `json:"evidence_url"`
		EvidenceSHA256          string `json:"evidence_sha256"`
		Reason                  string `json:"reason"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "验收请求格式无效"})
		return
	}
	state, err := h.Svc.SetDesktopAcceptance(code, req.Status, req.MinimumExecutorRevision,
		req.EvidenceURL, req.EvidenceSHA256, req.Reason, middleware.MustClaims(c).UserID)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, state)
}
