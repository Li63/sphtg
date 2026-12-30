package handlers

import (
	"errors"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/yuanxujie/geo-system/internal/app/middleware"
	"github.com/yuanxujie/geo-system/internal/domain/selfmedia"
	"github.com/yuanxujie/geo-system/internal/pkg/jwt"
)

func (h *SelfMediaHandler) manualReviewActor(c *gin.Context) (int64, int64, bool) {
	tenantID, ok := h.gate(c)
	if !ok {
		return 0, 0, false
	}
	claims := middleware.MustClaims(c)
	if jwt.Role(claims.Role) != jwt.RoleOrgAdmin {
		c.JSON(http.StatusForbidden, gin.H{"error": "仅企业管理员可人工核对发文记录", "code": "org_admin_required"})
		return 0, 0, false
	}
	return tenantID, claims.UserID, true
}

func writeManualReviewError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, selfmedia.ErrNotFound):
		c.JSON(http.StatusNotFound, gin.H{"error": "发文记录不存在"})
	case errors.Is(err, selfmedia.ErrManualRecordStale):
		c.JSON(http.StatusConflict, gin.H{"error": err.Error(), "code": "stale_record"})
	case errors.Is(err, selfmedia.ErrManualRiskConfirmationRequired):
		c.JSON(http.StatusConflict, gin.H{"error": err.Error(), "code": "risk_confirmation_required"})
	case errors.Is(err, selfmedia.ErrManualReviewEvidenceMissing):
		c.JSON(http.StatusConflict, gin.H{"error": err.Error(), "code": "review_evidence_missing"})
	case errors.Is(err, selfmedia.ErrManualRetryAlreadyUsed):
		c.JSON(http.StatusConflict, gin.H{"error": err.Error(), "code": "retry_already_used"})
	case errors.Is(err, selfmedia.ErrManualReviewUnavailable):
		c.JSON(http.StatusConflict, gin.H{"error": err.Error(), "code": "manual_review_unavailable"})
	case errors.Is(err, selfmedia.ErrManualRetryUnavailable):
		c.JSON(http.StatusConflict, gin.H{"error": err.Error(), "code": "manual_retry_unavailable"})
	case errors.Is(err, selfmedia.ErrManualReviewConflict):
		c.JSON(http.StatusConflict, gin.H{"error": err.Error(), "code": "manual_action_unavailable"})
	case errors.Is(err, selfmedia.ErrOnlinePublishNotAllowed):
		c.JSON(http.StatusForbidden, gin.H{"error": err.Error(), "code": "online_publish_disabled"})
	case errors.Is(err, selfmedia.ErrAcceptanceLocked):
		c.JSON(http.StatusConflict, gin.H{"error": err.Error(), "code": "acceptance_locked"})
	default:
		c.JSON(http.StatusInternalServerError, gin.H{"error": "人工核对操作失败"})
	}
}

func (h *SelfMediaHandler) ManualReviewRecord(c *gin.Context) {
	tenantID, userID, ok := h.manualReviewActor(c)
	if !ok {
		return
	}
	id, ok := parsePositiveID(c, "id")
	if !ok {
		return
	}
	var req struct {
		Outcome                       string `json:"outcome"`
		ExpectedToken                 string `json:"expected_token"`
		PlatformPostID                string `json:"platform_post_id"`
		PublishedURL                  string `json:"published_url"`
		PlatformPublishedAt           string `json:"platform_published_at"`
		ExactAccountArticleVerified   bool   `json:"exact_account_article_verified"`
		PlatformReviewStatus          string `json:"platform_review_status"`
		PlatformObservedAt            string `json:"platform_observed_at"`
		DuplicatePublishRiskConfirmed bool   `json:"duplicate_publish_risk_confirmed"`
	}
	if c.ShouldBindJSON(&req) != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请提交核对结果和记录版本"})
		return
	}
	var publishedAt time.Time
	if req.PlatformPublishedAt != "" {
		var err error
		publishedAt, err = time.Parse(time.RFC3339, req.PlatformPublishedAt)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "平台发布时间须为 RFC3339 格式"})
			return
		}
	}
	var observedAt time.Time
	if req.PlatformObservedAt != "" {
		var err error
		observedAt, err = time.Parse(time.RFC3339, req.PlatformObservedAt)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "平台列表核对时间须为 RFC3339 格式"})
			return
		}
	}
	evidence := selfmedia.ManualReviewEvidence{PlatformPostID: req.PlatformPostID,
		PublishedURL: req.PublishedURL, PlatformPublishedAt: publishedAt,
		ExactAccountArticleVerified: req.ExactAccountArticleVerified,
		PlatformReviewStatus:        req.PlatformReviewStatus, PlatformObservedAt: observedAt,
		DuplicatePublishRiskConfirmed: req.DuplicatePublishRiskConfirmed}
	if err := h.Svc.ManualReviewRecordWithEvidence(tenantID, id, userID, req.Outcome, req.ExpectedToken, evidence); err != nil {
		writeManualReviewError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"id": id, "status": req.Outcome})
}

func (h *SelfMediaHandler) ManualRetryRecord(c *gin.Context) {
	tenantID, userID, ok := h.manualReviewActor(c)
	if !ok {
		return
	}
	id, ok := parsePositiveID(c, "id")
	if !ok {
		return
	}
	var req struct {
		ReviewID                      int64  `json:"review_id"`
		ExpectedToken                 string `json:"expected_token"`
		DuplicatePublishRiskConfirmed bool   `json:"duplicate_publish_risk_confirmed"`
	}
	if c.ShouldBindJSON(&req) != nil || req.ReviewID <= 0 || req.ExpectedToken == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请提交当前记录版本和人工核对编号"})
		return
	}
	if err := h.Svc.ManualRetryRecord(tenantID, id, userID, req.ReviewID, req.ExpectedToken, req.DuplicatePublishRiskConfirmed); err != nil {
		writeManualReviewError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"id": id, "status": "pending"})
}

// ReviewDesktopPreSubmit records a tenant administrator's platform-side
// inspection. This opens a fresh dry-run only; it never requeues the record.
func (h *SelfMediaHandler) ReviewDesktopPreSubmit(c *gin.Context) {
	tenantID, userID, ok := h.manualReviewActor(c)
	if !ok {
		return
	}
	id, ok := parsePositiveID(c, "id")
	if !ok {
		return
	}
	var req struct {
		ExpectedToken                  string `json:"expected_token"`
		EvidenceSHA256                 string `json:"evidence_sha256"`
		PlatformObservedAt             string `json:"platform_observed_at"`
		ExactAccountArticleVerified    bool   `json:"exact_account_article_verified"`
		DraftOnlyVerified              bool   `json:"draft_only_verified"`
		PublishedAndReviewListsChecked bool   `json:"published_and_review_lists_checked"`
	}
	if c.ShouldBindJSON(&req) != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请提交确切记录的核验摘要"})
		return
	}
	observed, err := time.Parse(time.RFC3339, req.PlatformObservedAt)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "平台核验时间须为 RFC3339 格式"})
		return
	}
	reviewID, err := h.Svc.ReviewDesktopPreSubmit(tenantID, id, userID, selfmedia.DesktopPreSubmitReview{
		ExpectedToken: req.ExpectedToken, EvidenceSHA256: req.EvidenceSHA256,
		PlatformObservedAt: observed, ExactAccountArticleVerified: req.ExactAccountArticleVerified,
		DraftOnlyVerified:              req.DraftOnlyVerified,
		PublishedAndReviewListsChecked: req.PublishedAndReviewListsChecked,
	})
	if err != nil {
		writeManualReviewError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"id": id, "review_id": reviewID, "status": "dry_run_allowed"})
}

func (h *SelfMediaHandler) RetryDesktopPreSubmit(c *gin.Context) {
	tenantID, userID, ok := h.manualReviewActor(c)
	if !ok {
		return
	}
	id, ok := parsePositiveID(c, "id")
	if !ok {
		return
	}
	var req struct {
		ReviewID                       int64  `json:"review_id"`
		ExpectedToken                  string `json:"expected_token"`
		EvidenceSHA256                 string `json:"evidence_sha256"`
		PlatformObservedAt             string `json:"platform_observed_at"`
		ExactAccountArticleVerified    bool   `json:"exact_account_article_verified"`
		DraftOnlyVerified              bool   `json:"draft_only_verified"`
		PublishedAndReviewListsChecked bool   `json:"published_and_review_lists_checked"`
		SingleRecordRetryAuthorized    bool   `json:"single_record_retry_authorized"`
	}
	if c.ShouldBindJSON(&req) != nil || req.ReviewID <= 0 || req.ExpectedToken == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请提交当前记录版本和预提交核验编号"})
		return
	}
	observed, err := time.Parse(time.RFC3339, req.PlatformObservedAt)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "平台复核时间须为 RFC3339 格式"})
		return
	}
	if err := h.Svc.RetryDesktopPreSubmit(tenantID, id, userID, req.ReviewID, selfmedia.DesktopPreSubmitReview{
		ExpectedToken: req.ExpectedToken, EvidenceSHA256: req.EvidenceSHA256,
		PlatformObservedAt: observed, ExactAccountArticleVerified: req.ExactAccountArticleVerified,
		DraftOnlyVerified:              req.DraftOnlyVerified,
		PublishedAndReviewListsChecked: req.PublishedAndReviewListsChecked,
		SingleRecordRetryAuthorized:    req.SingleRecordRetryAuthorized,
	}); err != nil {
		writeManualReviewError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"id": id, "status": "pending"})
}

func (h *SelfMediaHandler) DesktopPreSubmitRecovery(c *gin.Context) {
	tenantID, _, ok := h.manualReviewActor(c)
	if !ok {
		return
	}
	id, ok := parsePositiveID(c, "id")
	if !ok {
		return
	}
	state, err := h.Svc.DesktopPreSubmitRecovery(tenantID, id)
	if err != nil {
		writeManualReviewError(c, err)
		return
	}
	c.JSON(http.StatusOK, state)
}
