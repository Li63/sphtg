// sensitivephrase.go 敏感话术模板 portal handlers(备语料)。
package handlers

import (
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"

	"github.com/yuanxujie/geo-system/internal/app/middleware"
	"github.com/yuanxujie/geo-system/internal/domain/sensitivephrase"
)

type SensitivePhraseHandler struct {
	Svc *sensitivephrase.Service
}

// List GET /api/v1/portal/sensitive-templates
func (h *SensitivePhraseHandler) List(c *gin.Context) {
	cl := middleware.MustClaims(c)
	rows, err := h.Svc.List(cl.TenantID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": rows})
}

// Create POST /api/v1/portal/sensitive-templates
func (h *SensitivePhraseHandler) Create(c *gin.Context) {
	cl := middleware.MustClaims(c)
	var req struct {
		Name        string   `json:"name" binding:"required"`
		Description string   `json:"description"`
		Phrases     []string `json:"phrases" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	t, err := h.Svc.Create(sensitivephrase.CreateInput{
		TenantID:    cl.TenantID,
		Name:        req.Name,
		Description: req.Description,
		Phrases:     req.Phrases,
		CreatedBy:   cl.UserID,
	})
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, t)
}

// Update PUT /api/v1/portal/sensitive-templates/:id
func (h *SensitivePhraseHandler) Update(c *gin.Context) {
	cl := middleware.MustClaims(c)
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	var req struct {
		Name        *string   `json:"name"`
		Description *string   `json:"description"`
		Phrases     *[]string `json:"phrases"`
		Enabled     *int8     `json:"enabled"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	t, err := h.Svc.Update(sensitivephrase.UpdateInput{
		ID:          id,
		TenantID:    cl.TenantID,
		Name:        req.Name,
		Description: req.Description,
		Phrases:     req.Phrases,
		Enabled:     req.Enabled,
	})
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, t)
}

// Delete DELETE /api/v1/portal/sensitive-templates/:id
func (h *SensitivePhraseHandler) Delete(c *gin.Context) {
	cl := middleware.MustClaims(c)
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	if err := h.Svc.Delete(cl.TenantID, id); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}
