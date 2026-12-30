package handlers

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/yuanxujie/geo-system/internal/domain/node"
	"github.com/yuanxujie/geo-system/internal/domain/tenant"
)

// StationGroupLicenseHandler 管理并校验 web_group 节点授权。
type StationGroupLicenseHandler struct {
	Svc     *node.Service
	Tenants *tenant.Service
}

type stationGroupLicenseIssueReq struct {
	AgentTenantID int64    `json:"agent_tenant_id"`
	Label         string   `json:"label"`
	Domains       []string `json:"domains"`
	InstanceQuota int      `json:"instance_quota"`
	ExpiresAt     string   `json:"expires_at"`
	Fingerprint   string   `json:"fingerprint"`
}

// Issue 由受保护的超管端点签发 web_group 节点授权；明文密钥只返回一次。
func (h *StationGroupLicenseHandler) Issue(c *gin.Context) {
	var req stationGroupLicenseIssueReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "参数错误: " + err.Error()})
		return
	}
	if h.Tenants != nil {
		org, err := h.Tenants.Get(req.AgentTenantID)
		if err != nil || org == nil || org.OrgType != "agent" {
			c.JSON(http.StatusBadRequest, gin.H{"error": "license 只能签发给代理"})
			return
		}
		if org.StationGroupAgentEnabled == 0 {
			c.JSON(http.StatusForbidden, gin.H{"error": "该代理未开通站群功能"})
			return
		}
	}
	var expiresAt *time.Time
	if raw := strings.TrimSpace(req.ExpiresAt); raw != "" {
		parsed, err := time.Parse(time.RFC3339, raw)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "expires_at 格式应为 RFC3339"})
			return
		}
		expiresAt = &parsed
	}
	lic, err := h.Svc.IssueStationGroup(req.AgentTenantID, req.Label, expiresAt, node.StationGroupGrant{
		Enabled:       true,
		Domains:       req.Domains,
		InstanceQuota: req.InstanceQuota,
		Fingerprint:   req.Fingerprint,
	})
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"license_key": lic.LicenseKey,
		"license":     lic.View(),
	})
}

type stationGroupLicenseVerifyReq struct {
	LicenseKey  string `json:"license_key"`
	Fingerprint string `json:"fingerprint"`
}

// Verify 是 web_group node 的公开心跳端点；不依赖 GEO 用户令牌，以高熵 license 鉴权。
func (h *StationGroupLicenseHandler) Verify(c *gin.Context) {
	var req stationGroupLicenseVerifyReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"valid": false, "revoked": true, "reason": "invalid_request"})
		return
	}
	result, err := h.Svc.VerifyStationGroup(req.LicenseKey, req.Fingerprint, c.ClientIP())
	if err != nil {
		if errors.Is(err, node.ErrLicenseInvalid) ||
			errors.Is(err, node.ErrStationGroupDisabled) ||
			errors.Is(err, node.ErrStationGroupFingerprintMismatch) {
			c.JSON(http.StatusForbidden, result)
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"valid": false, "revoked": false, "reason": "temporary_error"})
		return
	}
	c.JSON(http.StatusOK, result)
}
