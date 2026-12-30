package handlers

import (
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/yuanxujie/geo-system/internal/domain/apikey"
)

// APIKeyHandler manages enterprise portal API keys for org_admin users.
type APIKeyHandler struct {
	Svc *apikey.Service
}

type createAPIKeyReq struct {
	Name          string `json:"name"`
	UserID        int64  `json:"user_id"`
	ExpiresInDays int    `json:"expires_in_days"`
}

// List GET /api/v1/portal/api-keys — requires org_admin.
func (h *APIKeyHandler) List(c *gin.Context) {
	cl, ok := portalOwnerClaims(c)
	if !ok {
		return
	}
	items, err := h.Svc.List(c.Request.Context(), cl.TenantID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	if items == nil {
		items = []apikey.APIKeyView{}
	}
	c.JSON(http.StatusOK, gin.H{"items": items})
}

// Create POST /api/v1/portal/api-keys — requires org_admin.
func (h *APIKeyHandler) Create(c *gin.Context) {
	cl, ok := portalOwnerClaims(c)
	if !ok {
		return
	}
	var req createAPIKeyReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数格式错误"})
		return
	}
	if req.ExpiresInDays < 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "expires_in_days 不能为负数"})
		return
	}
	var expiresAt *time.Time
	if req.ExpiresInDays > 0 {
		t := time.Now().Add(time.Duration(req.ExpiresInDays) * 24 * time.Hour)
		expiresAt = &t
	}

	res, err := h.Svc.Create(c.Request.Context(), apikey.CreateInput{
		TenantID:   cl.TenantID,
		CreatorID:  cl.UserID,
		BindUserID: req.UserID,
		Name:       req.Name,
		ExpiresAt:  expiresAt,
	})
	if err != nil {
		if errors.Is(err, apikey.ErrInvalidName) || errors.Is(err, apikey.ErrInvalidBindUser) {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusCreated, gin.H{
		"item": res.Item,
		"key":  res.PlainKey,
	})
}

// Revoke DELETE /api/v1/portal/api-keys/:id — requires org_admin.
func (h *APIKeyHandler) Revoke(c *gin.Context) {
	cl, ok := portalOwnerClaims(c)
	if !ok {
		return
	}
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "无效的密钥 ID"})
		return
	}
	if err := h.Svc.Revoke(c.Request.Context(), cl.TenantID, id); err != nil {
		if errors.Is(err, apikey.ErrNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}
