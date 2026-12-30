package handlers

import (
	"context"
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/yuanxujie/geo-system/internal/domain/selfmedia"
)

func (h *SelfMediaHandler) PauseRecordIntervention(c *gin.Context) {
	h.recordIntervention(c, h.Svc.PauseOnlineIntervention)
}

func (h *SelfMediaHandler) ResumeRecordIntervention(c *gin.Context) {
	h.recordIntervention(c, h.Svc.ResumeOnlineIntervention)
}

func (h *SelfMediaHandler) recordIntervention(c *gin.Context, apply func(context.Context, int64, int64, int64) (selfmedia.OnlineInterventionResult, error)) {
	tenantID, userID, ok := h.manualReviewActor(c)
	if !ok {
		return
	}
	id, ok := parsePositiveID(c, "id")
	if !ok {
		return
	}
	result, err := apply(c.Request.Context(), tenantID, id, userID)
	if err == nil {
		c.JSON(http.StatusOK, result)
		return
	}
	var code string
	switch {
	case errors.Is(err, selfmedia.ErrNotFound):
		c.JSON(http.StatusNotFound, gin.H{"error": "发文记录不存在"})
		return
	case errors.Is(err, selfmedia.ErrRecordNotRunning):
		code = "not_running"
	case errors.Is(err, selfmedia.ErrInterventionNotAllowed):
		code = "intervention_not_allowed"
	case errors.Is(err, selfmedia.ErrFinalSubmitLocked):
		code = "final_submit_locked"
	case errors.Is(err, selfmedia.ErrEngineUnsupported):
		code = "engine_unsupported"
	case errors.Is(err, selfmedia.ErrInterventionTimeout):
		code = "intervention_timeout"
	case errors.Is(err, selfmedia.ErrPublishSessionNotFound):
		code = "publish_session_not_found"
	case errors.Is(err, selfmedia.ErrAttemptMismatch):
		code = "attempt_mismatch"
	default:
		c.JSON(http.StatusInternalServerError, gin.H{"error": "人工介入操作失败"})
		return
	}
	c.JSON(http.StatusConflict, gin.H{"error": err.Error(), "code": code})
}
