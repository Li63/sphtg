package handlers

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/yuanxujie/geo-system/internal/app/middleware"
	"github.com/yuanxujie/geo-system/internal/domain/selfmedia"
)

func (h *SelfMediaHandler) AdminListDesktopAutoApproval(c *gin.Context) {
	items := make([]selfmedia.DesktopAutoApproval, 0, 7)
	for _, code := range []string{"csdn", "baijiahao", "sohu", "toutiao", "jianshu", "zhihu", "eastmoney"} {
		state, err := h.Svc.DesktopAutoApproval(code)
		if err != nil {
			c.JSON(http.StatusServiceUnavailable, gin.H{"code": "desktop_auto_approval_unavailable", "error": "桌面自动批准状态暂时无法读取"})
			return
		}
		items = append(items, state)
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, gin.H{"items": items})
}

// AdminSupplementDesktopReceipt attaches a later platform-list receipt to an
// already successful ID-less desktop submission. It cannot publish or approve.
func (h *SelfMediaHandler) AdminSupplementDesktopReceipt(c *gin.Context) {
	id, ok := parsePositiveID(c, "id")
	if !ok {
		return
	}
	var req struct {
		TenantID                    int64  `json:"tenant_id" binding:"required"`
		ArticleID                   int64  `json:"article_id" binding:"required"`
		AccountID                   int64  `json:"account_id" binding:"required"`
		PlatformCode                string `json:"platform_code" binding:"required"`
		ExpectedToken               string `json:"expected_token" binding:"required"`
		PlatformPostID              string `json:"platform_post_id" binding:"required"`
		PublishedURL                string `json:"published_url" binding:"required"`
		PlatformReviewStatus        string `json:"platform_review_status" binding:"required"`
		PlatformObservedAt          string `json:"platform_observed_at" binding:"required"`
		EvidenceSource              string `json:"evidence_source" binding:"required"`
		ExactAccountArticleVerified bool   `json:"exact_account_article_verified"`
	}
	if c.ShouldBindJSON(&req) != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请提交确切账号文章与平台收稿凭证"})
		return
	}
	observedAt, err := time.Parse(time.RFC3339, req.PlatformObservedAt)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "平台核验时间须为 RFC3339 格式"})
		return
	}
	eventID, err := h.Svc.SupplementDesktopReceipt(selfmedia.DesktopReceiptSupplementInput{
		TenantID: req.TenantID, RecordID: id, ArticleID: req.ArticleID, AccountID: req.AccountID,
		PlatformCode: req.PlatformCode, ExpectedToken: req.ExpectedToken,
		PlatformPostID: req.PlatformPostID, PublishedURL: req.PublishedURL,
		PlatformReviewStatus: req.PlatformReviewStatus, PlatformObservedAt: observedAt,
		EvidenceSource: req.EvidenceSource, ExactAccountArticleVerified: req.ExactAccountArticleVerified,
		ActorUserID: middleware.MustClaims(c).UserID,
	})
	if err != nil {
		if errors.Is(err, selfmedia.ErrNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "发文记录不存在"})
		} else if errors.Is(err, selfmedia.ErrManualReviewConflict) {
			c.JSON(http.StatusConflict, gin.H{"error": "记录或收稿凭证与原审计不匹配", "code": "receipt_supplement_conflict"})
		} else {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "补录平台收稿凭证失败"})
		}
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, gin.H{"id": id, "receipt_event_id": eventID, "status": "supplemented"})
}

func (h *SelfMediaHandler) AdminDesktopReceiptSupplementCandidate(c *gin.Context) {
	id, ok := parsePositiveID(c, "id")
	if !ok {
		return
	}
	candidate, err := h.Svc.DesktopReceiptSupplementCandidate(id)
	if err != nil {
		if errors.Is(err, selfmedia.ErrNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "发文记录不存在"})
		} else if errors.Is(err, selfmedia.ErrManualReviewConflict) {
			c.JSON(http.StatusConflict, gin.H{"error": "记录当前不符合收据补录条件", "code": "receipt_supplement_conflict"})
		} else {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "读取补录候选记录失败"})
		}
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, candidate)
}

func (h *SelfMediaHandler) AdminDesktopAutoApprovalHistory(c *gin.Context) {
	code := strings.TrimSpace(c.Param("code"))
	if !selfmedia.DesktopAutoSupported(code) {
		c.JSON(http.StatusNotFound, gin.H{"error": "未知平台"})
		return
	}
	items, err := h.Svc.DesktopAutoApprovalHistory(code)
	if err != nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"code": "desktop_auto_approval_unavailable", "error": "批准历史暂时无法读取"})
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, gin.H{"items": items})
}

func (h *SelfMediaHandler) AdminSetDesktopAutoApproval(c *gin.Context) {
	code := strings.TrimSpace(c.Param("code"))
	var req struct {
		Status                  string `json:"status" binding:"required"`
		MinimumExecutorRevision string `json:"minimum_executor_revision"`
		EvidenceURL             string `json:"evidence_url"`
		EvidenceSHA256          string `json:"evidence_sha256"`
		Reason                  string `json:"reason"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "自动批准请求格式无效"})
		return
	}
	state, err := h.Svc.SetDesktopAutoApproval(code, req.Status, req.MinimumExecutorRevision,
		req.EvidenceURL, req.EvidenceSHA256, req.Reason, middleware.MustClaims(c).UserID)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, state)
}

func (h *SelfMediaHandler) AdminConfirmDesktopAutoCanary(c *gin.Context) {
	code := strings.TrimSpace(c.Param("code"))
	if !selfmedia.DesktopAutoSupported(code) {
		c.JSON(http.StatusNotFound, gin.H{"error": "未知平台"})
		return
	}
	startedAt, err := h.Svc.ConfirmDesktopAutoCanary(code, middleware.MustClaims(c).UserID)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, gin.H{"platform_code": code, "observation_started_at": startedAt})
}
