package handlers

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/yuanxujie/geo-system/internal/app/middleware"
	"github.com/yuanxujie/geo-system/internal/domain/desktoplogin"
	"github.com/yuanxujie/geo-system/internal/domain/platformaccount"
	"github.com/yuanxujie/geo-system/internal/domain/selfmedia"
)

type desktopPublishEventRequest struct {
	AttemptID     string          `json:"attempt_id"`
	LeaseID       string          `json:"lease_id"`
	EventSequence uint64          `json:"event_sequence"`
	AgentName     string          `json:"agent_name"`
	EventType     string          `json:"event_type"`
	ControlMode   string          `json:"control_mode"`
	CurrentStep   string          `json:"current_step"`
	Progress      uint8           `json:"progress_percent"`
	Payload       json.RawMessage `json:"payload"`
	OccurredAt    *time.Time      `json:"occurred_at"`
}

func desktopPublishActor(c *gin.Context) (middleware.DesktopActor, bool) {
	actor := middleware.MustDesktopActor(c)
	if !desktoplogin.CanRegisterDevice(actor.Role) {
		desktopError(c, http.StatusForbidden, "role_mismatch", "当前账号不是企业用户")
		return actor, false
	}
	return actor, true
}

func (h *DesktopLoginHandler) ExecutorHeartbeat(c *gin.Context) {
	actor, ok := desktopPublishActor(c)
	if !ok {
		return
	}
	var req struct {
		Revision string `json:"executor_revision"`
	}
	_ = c.ShouldBindJSON(&req)
	control, err := h.Selfmedia.DesktopExecutorHeartbeat(c.Request.Context(), actor.TenantID, actor.DeviceID, req.Revision)
	if err != nil {
		desktopPublishError(c, err)
		return
	}
	c.JSON(http.StatusOK, control)
}

func (h *DesktopLoginHandler) ClaimPublishTask(c *gin.Context) {
	actor, ok := desktopPublishActor(c)
	if !ok {
		return
	}
	var req struct {
		Revision       string `json:"executor_revision"`
		BatchAutoFinal bool   `json:"batch_auto_final"`
	}
	_ = c.ShouldBindJSON(&req)
	if strings.TrimSpace(req.Revision) == "" || strings.TrimSpace(req.Revision) != actor.ClientVersion {
		desktopError(c, http.StatusConflict, "client_revision_mismatch", "客户端版本上报不一致，请更新客户端后重试")
		return
	}
	result, err := h.Selfmedia.ClaimDesktopPublishBatchTask(c.Request.Context(), actor.TenantID, actor.DeviceID, req.Revision, req.BatchAutoFinal)
	if err != nil {
		desktopPublishError(c, err)
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, result)
}

func (h *DesktopLoginHandler) PublishTaskAsset(c *gin.Context) {
	actor, ok := desktopPublishActor(c)
	if !ok {
		return
	}
	recordID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || recordID <= 0 {
		desktopError(c, http.StatusBadRequest, "invalid_record", "发布记录无效")
		return
	}
	asset, err := h.Selfmedia.DesktopPublishAsset(c.Request.Context(), actor.TenantID, actor.DeviceID, recordID, c.Param("assetId"))
	if err != nil {
		desktopPublishError(c, err)
		return
	}
	c.Header("Cache-Control", "no-store")
	c.Header("X-Content-Type-Options", "nosniff")
	c.Header("X-Geo-Asset-SHA256", asset.SHA256)
	c.Data(http.StatusOK, asset.ContentType, asset.Data)
}

func (h *DesktopLoginHandler) PrepareDryRun(c *gin.Context) {
	actor, ok := desktopPublishActor(c)
	if !ok {
		return
	}
	var req struct {
		AccountID          int64 `json:"account_id"`
		ArticleID          int64 `json:"article_id"`
		DeclareAIGenerated bool  `json:"declare_ai_generated"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		desktopError(c, http.StatusBadRequest, "invalid_request", "dry-run 参数格式无效")
		return
	}
	account, _, err := h.accountForOperation(c.Request.Context(), actor.TenantID, req.AccountID, desktoplogin.KindSelfMedia)
	if err != nil {
		h.accountError(c, err)
		return
	}
	if !canPrepareDesktopDryRun(actor, account) {
		desktopError(c, http.StatusForbidden, "forbidden", "无权使用该账号或账号尚无登录态")
		return
	}
	result, err := h.Selfmedia.PrepareDesktopDryRun(c.Request.Context(), selfmedia.DesktopDryRunPrepareInput{
		TenantID: actor.TenantID, DeviceID: actor.DeviceID, ClientVersion: actor.ClientVersion,
		AccountID: req.AccountID, ArticleID: req.ArticleID, DeclareAIGenerated: req.DeclareAIGenerated,
	})
	if err != nil {
		desktopPublishError(c, err)
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, result)
}

func canPrepareDesktopDryRun(actor middleware.DesktopActor, account *platformaccount.Account) bool {
	return account != nil && desktoplogin.CanOpenAccount(actor.Role, actor.TenantID, actor.UserID,
		account.TenantID, account.CreatedBy, account.IsPublicPool == 1) && strings.TrimSpace(account.CookiesCipher) != ""
}

func (h *DesktopLoginHandler) DryRunAsset(c *gin.Context) {
	actor, ok := desktopPublishActor(c)
	if !ok {
		return
	}
	asset, err := h.Selfmedia.DesktopDryRunAsset(c.Request.Context(), actor.TenantID, actor.DeviceID, c.Param("id"), c.Param("assetId"))
	if err != nil {
		desktopPublishError(c, err)
		return
	}
	c.Header("Cache-Control", "no-store")
	c.Header("X-Content-Type-Options", "nosniff")
	c.Header("X-Geo-Asset-SHA256", asset.SHA256)
	c.Data(http.StatusOK, asset.ContentType, asset.Data)
}

func (h *DesktopLoginHandler) CompleteDryRun(c *gin.Context) {
	actor, ok := desktopPublishActor(c)
	if !ok {
		return
	}
	var req selfmedia.DesktopDryRunCompleteInput
	if err := c.ShouldBindJSON(&req); err != nil {
		desktopError(c, http.StatusBadRequest, "invalid_request", "dry-run 结果格式无效")
		return
	}
	result, err := h.Selfmedia.CompleteDesktopDryRun(c.Request.Context(), actor.TenantID, actor.DeviceID, c.Param("id"), req)
	if err != nil {
		desktopPublishError(c, err)
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, result)
}

func desktopEventInput(c *gin.Context, actor middleware.DesktopActor) (selfmedia.DesktopEventInput, bool) {
	recordID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || recordID <= 0 {
		desktopError(c, http.StatusBadRequest, "invalid_record", "发布记录无效")
		return selfmedia.DesktopEventInput{}, false
	}
	var req desktopPublishEventRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		desktopError(c, http.StatusBadRequest, "invalid_request", "任务事件格式无效")
		return selfmedia.DesktopEventInput{}, false
	}
	occurredAt := time.Now()
	if req.OccurredAt != nil {
		occurredAt = *req.OccurredAt
	}
	return selfmedia.DesktopEventInput{RecordID: recordID, AttemptID: strings.TrimSpace(req.AttemptID),
		LeaseID: strings.TrimSpace(req.LeaseID), DeviceID: actor.DeviceID, EventSequence: req.EventSequence,
		AgentName: req.AgentName, EventType: req.EventType, ControlMode: req.ControlMode,
		CurrentStep: req.CurrentStep, Progress: req.Progress, Payload: req.Payload, OccurredAt: occurredAt}, true
}

func (h *DesktopLoginHandler) PublishTaskEvent(c *gin.Context) {
	actor, ok := desktopPublishActor(c)
	if !ok {
		return
	}
	input, ok := desktopEventInput(c, actor)
	if !ok {
		return
	}
	if err := h.Selfmedia.AppendDesktopPublishEvent(c.Request.Context(), actor.TenantID, input); err != nil {
		desktopPublishError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

func (h *DesktopLoginHandler) RenewPublishTaskLease(c *gin.Context) {
	actor, ok := desktopPublishActor(c)
	if !ok {
		return
	}
	input, ok := desktopEventInput(c, actor)
	if !ok {
		return
	}
	control, err := h.Selfmedia.RenewDesktopPublishLease(c.Request.Context(), actor.TenantID, input)
	if err != nil {
		desktopPublishError(c, err)
		return
	}
	c.JSON(http.StatusOK, control)
}

func (h *DesktopLoginHandler) FinalSubmitCheckpoint(c *gin.Context) {
	actor, ok := desktopPublishActor(c)
	if !ok {
		return
	}
	input, ok := desktopEventInput(c, actor)
	if !ok {
		return
	}
	result, err := h.Selfmedia.CheckpointDesktopFinalSubmit(c.Request.Context(), actor.TenantID, input)
	if err != nil {
		desktopPublishError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"ok":              true,
		"armed":           result.Armed,
		"already_started": result.AlreadyStarted,
	})
}

func (h *DesktopLoginHandler) CompletePublishTask(c *gin.Context) {
	actor, ok := desktopPublishActor(c)
	if !ok {
		return
	}
	recordID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || recordID <= 0 {
		desktopError(c, http.StatusBadRequest, "invalid_record", "发布记录无效")
		return
	}
	var req struct {
		AttemptID         string     `json:"attempt_id"`
		LeaseID           string     `json:"lease_id"`
		EventSequence     uint64     `json:"event_sequence"`
		PlatformPostID    string     `json:"platform_post_id"`
		PublishedURL      string     `json:"published_url"`
		PublishedAt       *time.Time `json:"published_at"`
		SubmissionReceipt string     `json:"submission_receipt"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		desktopError(c, http.StatusBadRequest, "invalid_request", "发布结果格式无效")
		return
	}
	if err := h.Selfmedia.CompleteDesktopPublish(c.Request.Context(), actor.TenantID, selfmedia.DesktopCompleteInput{
		RecordID: recordID, AttemptID: req.AttemptID, LeaseID: req.LeaseID, DeviceID: actor.DeviceID,
		EventSequence: req.EventSequence, PlatformPostID: req.PlatformPostID,
		PublishedURL: req.PublishedURL, PublishedAt: req.PublishedAt, SubmissionReceipt: req.SubmissionReceipt,
	}); err != nil {
		desktopPublishError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

func (h *DesktopLoginHandler) FailPublishTask(c *gin.Context) {
	actor, ok := desktopPublishActor(c)
	if !ok {
		return
	}
	input, ok := desktopEventInput(c, actor)
	if !ok {
		return
	}
	var payload struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	}
	_ = json.Unmarshal(input.Payload, &payload)
	if err := h.Selfmedia.FailDesktopPublish(c.Request.Context(), actor.TenantID, input, payload.Code, payload.Message); err != nil {
		desktopPublishError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

func (h *DesktopLoginHandler) ReleasePublishTask(c *gin.Context) {
	actor, ok := desktopPublishActor(c)
	if !ok {
		return
	}
	input, ok := desktopEventInput(c, actor)
	if !ok {
		return
	}
	if err := h.Selfmedia.ReleaseDesktopPublish(c.Request.Context(), actor.TenantID, input); err != nil {
		desktopPublishError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

func desktopPublishError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, selfmedia.ErrDesktopDryRunInput):
		desktopError(c, http.StatusBadRequest, "dry_run_invalid", "dry-run 参数、账号或文章不满足安全要求")
	case errors.Is(err, selfmedia.ErrDesktopDryRunConflict):
		desktopError(c, http.StatusConflict, "dry_run_conflict", "dry-run 已过期、已完成或发布输入发生变化")
	case errors.Is(err, selfmedia.ErrDesktopLeaseConflict):
		desktopError(c, http.StatusConflict, "publish_lease_conflict", "任务租约已失效或已由其他执行器接管")
	case errors.Is(err, selfmedia.ErrDesktopEventGap):
		desktopError(c, http.StatusConflict, "publish_event_gap", "任务事件序号不连续，请先补报未确认事件")
	case errors.Is(err, selfmedia.ErrDesktopUnsafeResult):
		desktopError(c, http.StatusConflict, "publish_result_unknown", "平台结果不足以确认发布成功")
	case errors.Is(err, selfmedia.ErrDesktopUnsafeCheckpoint):
		desktopError(c, http.StatusConflict, "publish_checkpoint_invalid", "最终提交检查点与当前任务文章不一致")
	case errors.Is(err, selfmedia.ErrDesktopSubmitStarted):
		desktopError(c, http.StatusConflict, "publish_checkpoint_already_started", "最终提交检查点已存在，禁止再次提交")
	case errors.Is(err, selfmedia.ErrFinalSubmitCircuitOpen):
		desktopError(c, http.StatusConflict, "platform_circuit_open", "平台故障保护已暂停发布")
	case errors.Is(err, selfmedia.ErrNotFound):
		desktopError(c, http.StatusNotFound, "not_found", "任务或素材不存在")
	default:
		desktopError(c, http.StatusInternalServerError, "desktop_publish_failed", "桌面发布任务处理失败")
	}
}
