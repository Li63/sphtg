package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/yuanxujie/geo-system/desktop-login/internal/api"
	"github.com/yuanxujie/geo-system/desktop-login/internal/credential"
	"github.com/yuanxujie/geo-system/desktop-login/internal/sidecar"
	"github.com/yuanxujie/geo-system/desktop-login/internal/version"
)

const (
	internalDryRunTimeout           = 12 * time.Minute
	internalDryRunMaxStatusFailures = 3
	internalDryRunSampleTitle       = "桌面发布安全联调（不会正式发布）"
	internalToutiaoSamplePrefix     = "头条预填-"
)

// InternalCapabilities exposes only non-sensitive feature switches. The real
// dry-run implementation remains hard-disabled in production builds even if a
// caller invokes the Wails method directly.
type InternalCapabilities struct {
	DesktopDryRun       bool `json:"desktop_dry_run"`
	TargetArticleDryRun bool `json:"target_article_dry_run"`
	QueuePublishing     bool `json:"queue_publishing"`
}

type InternalDryRunResult struct {
	PlatformCode    string `json:"platform_code"`
	Status          string `json:"status"`
	MaxProgress     uint8  `json:"max_progress"`
	OpenedEditor    bool   `json:"opened_editor"`
	HumanActivity   bool   `json:"human_activity"`
	HumanEventType  string `json:"human_event_type,omitempty"`
	ParallelHuman   bool   `json:"parallel_human"`
	FinalCheckpoint bool   `json:"final_checkpoint"`
	PlatformPostID  string `json:"platform_post_id"`
}

func (a *App) InternalCapabilities() InternalCapabilities {
	return InternalCapabilities{DesktopDryRun: internalDryRunEnabled, TargetArticleDryRun: targetArticleDryRunEnabled, QueuePublishing: regularPublishingEnabled}
}

// RunInternalDesktopDryRun is an internal-build-only acceptance path. It uses
// the saved account bundle in native memory, never creates a publish record,
// never acknowledges a final checkpoint, and requires the sidecar to return
// the explicit "dry-run" marker before reporting success.
func (a *App) RunInternalDesktopDryRun(input AccountInput) (*InternalDryRunResult, error) {
	if !internalDryRunEnabled {
		return nil, errors.New("当前安装包未启用内部 dry-run")
	}
	if err := validateAccountInput(input); err != nil {
		return nil, err
	}
	if input.Kind != "selfmedia" {
		return nil, errors.New("内部 dry-run 仅支持自媒体账号")
	}

	a.launchMu.Lock()
	defer a.launchMu.Unlock()
	if a.hasActiveSession() {
		return nil, errors.New("请先结束当前登录或打开平台会话")
	}
	if a.publishTaskActive() {
		return nil, errors.New("线上发起的桌面发布任务正在执行，不能启动 dry-run")
	}
	browserStatus := a.currentBrowser()
	if !browserStatus.Available || strings.TrimSpace(browserStatus.ExecutablePath) == "" {
		return nil, errors.New("未检测到 Google Chrome，请先下载安装")
	}
	publisher, ok := a.sidecar.(publishSidecar)
	if !ok {
		return nil, errors.New("桌面发布 sidecar 不支持 dry-run")
	}
	if err := publisher.SetBrowserPath(browserStatus.ExecutablePath); err != nil {
		return nil, err
	}

	coordinator := a.publisher
	if coordinator == nil {
		return nil, errors.New("桌面发布主 Agent 尚未启动")
	}
	coordinator.Stop()
	if regularPublishingEnabled {
		defer coordinator.Start(a.context())
	}
	coordinator.update(func(view *PublishAgentView) {
		*view = PublishAgentView{
			Active: true, CurrentAgent: "PreflightAgent",
			CurrentStep: "准备内部安全 dry-run", ControlMode: "agent", ProgressPercent: 1,
			Status: "running", UpdatedAt: time.Now(),
		}
	})

	client, err := a.client()
	if err != nil {
		coordinator.setIdleError(err)
		return nil, err
	}
	requestID, err := randomID()
	if err != nil {
		coordinator.setIdleError(err)
		return nil, err
	}
	ctx, cancel := context.WithTimeout(a.context(), internalDryRunTimeout)
	defer cancel()
	response, err := client.OpenAccount(ctx, input.AccountID, api.OpenAccountRequest{
		ClientRequestID: requestID,
		Kind:            input.Kind,
	})
	if err != nil {
		coordinator.setIdleError(err)
		return nil, err
	}
	session := response.Session()
	defer a.cancelCloudSession(client, session.ID)
	if err := validateOpenManifest(session.Manifest); err != nil {
		coordinator.setIdleError(err)
		return nil, err
	}
	platformCode := session.Manifest.PlatformCode
	if !internalDryRunPlatformAllowed(platformCode) {
		err := errors.New("当前内部验收入口不支持该自媒体平台")
		coordinator.setIdleError(err)
		return nil, err
	}
	coordinator.update(func(view *PublishAgentView) { view.PlatformCode = platformCode })
	if versionLess(version.Client, session.Manifest.MinClientVersion) {
		err := fmt.Errorf("客户端版本过低，需要升级到 %s", session.Manifest.MinClientVersion)
		coordinator.setIdleError(err)
		return nil, err
	}
	sampleTitle := internalDryRunSampleTitle
	if platformCode == "toutiao" {
		sampleTitle = internalToutiaoSampleTitle(string(session.ID))
	}
	if platformCode == "toutiao" {
		preflight, preflightErr := client.InternalPreSubmitPreflight(ctx, input.AccountID, api.InternalPreSubmitPreflightRequest{
			SessionID: session.ID, PlatformCode: platformCode, SampleTitle: sampleTitle,
		})
		if preflightErr != nil || !internalToutiaoSystemPreflightClear(preflight) {
			err := errors.New("头条样例的系统记录或账号占用未核清，预填写已停止")
			coordinator.setIdleError(err)
			return nil, err
		}
	}
	config, err := client.DryRunPublishConfig(ctx, input.AccountID)
	if err != nil {
		coordinator.setIdleError(err)
		return nil, err
	}
	if config.AccountID != input.AccountID || config.PlatformCode != platformCode ||
		config.CredentialVersion != session.ExpectedCredentialVersion {
		err := errors.New("账号发布参数与当前登录会话不一致，dry-run 已停止")
		coordinator.setIdleError(err)
		return nil, err
	}
	if platformCode == "toutiao" && strings.TrimSpace(config.PlatformSubjectHash) == "" {
		err := errors.New("头条账号主体未核清，预填写已停止")
		coordinator.setIdleError(err)
		return nil, err
	}
	bundle, err := credential.NormalizeAndValidate(withPrimaryOrigin(response.Bundle, session.Manifest), session.Manifest)
	response.Bundle = api.BundleV2{}
	if err != nil {
		err = fmt.Errorf("已保存登录态不符合当前平台安全规则: %w", err)
		coordinator.setIdleError(err)
		return nil, err
	}
	sessionID := "internal-dry-run-" + requestID
	params := newInternalDryRunParams(input.AccountID, sessionID, platformCode, bundle)
	params.Article.Title = sampleTitle
	params.Account.AccountName = config.AccountName
	params.Account.LoginName = config.LoginName
	params.Account.PlatformSubjectHash = config.PlatformSubjectHash
	params.Account.ExtraConfig = config.ExtraConfig
	params.Account.SensitiveConfig = config.SensitiveConfig
	assetDirectory, err := attachInternalDryRunFixture(&params)
	if err != nil {
		coordinator.setIdleError(err)
		return nil, err
	}
	defer os.RemoveAll(assetDirectory)
	startCtx, startCancel := context.WithTimeout(ctx, 30*time.Second)
	_, err = publisher.PublishStart(startCtx, params)
	startCancel()
	params.Account = sidecar.PublishAccount{}
	for key := range config.SensitiveConfig {
		config.SensitiveConfig[key] = ""
		delete(config.SensitiveConfig, key)
	}
	config = nil
	bundle = api.BundleV2{}
	if err != nil {
		closeCtx, closeCancel := context.WithTimeout(context.Background(), 5*time.Second)
		_ = publisher.PublishCancel(closeCtx, sessionID)
		_ = publisher.PublishClose(closeCtx, sessionID)
		closeCancel()
		coordinator.setIdleError(err)
		return nil, err
	}
	if err := coordinator.attachLocalTaskControl(sessionID, cancel); err != nil {
		closeCtx, closeCancel := context.WithTimeout(context.Background(), 5*time.Second)
		_ = publisher.PublishCancel(closeCtx, sessionID)
		_ = publisher.PublishClose(closeCtx, sessionID)
		closeCancel()
		coordinator.setIdleError(err)
		return nil, err
	}
	defer coordinator.detachLocalTaskControl(sessionID)
	defer func() {
		closeCtx, closeCancel := context.WithTimeout(context.Background(), 5*time.Second)
		_ = publisher.PublishClose(closeCtx, sessionID)
		closeCancel()
	}()

	result := &InternalDryRunResult{PlatformCode: platformCode, Status: "running"}
	var sequence uint64
	statusFailures := 0
	toutiaoRecheckApproved := false
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			cancelCtx, cancelRun := context.WithTimeout(context.Background(), 5*time.Second)
			_ = publisher.PublishCancel(cancelCtx, sessionID)
			cancelRun()
			message := "内部 dry-run 超时，已安全停止"
			status := "failed"
			if errors.Is(ctx.Err(), context.Canceled) {
				message = "模拟已取消，未进入最终提交"
				status = "cancelled"
			}
			if status == "cancelled" {
				return finishInternalDryRunCancelled(coordinator, result), nil
			}
			coordinator.finishView(status, message, "")
			return nil, errors.New(message)
		case <-ticker.C:
			statusCtx, statusCancel := context.WithTimeout(ctx, 10*time.Second)
			status, statusErr := publisher.PublishStatus(statusCtx, sessionID, sequence)
			statusCancel()
			if statusErr != nil {
				statusFailures++
				if statusFailures >= internalDryRunMaxStatusFailures {
					err := errors.New("桌面发布 sidecar 连接中断，dry-run 已安全停止")
					coordinator.setIdleError(err)
					return nil, err
				}
				continue
			}
			statusFailures = 0
			if status.Progress > result.MaxProgress {
				result.MaxProgress = status.Progress
			}
			if status.CheckpointRequested {
				result.FinalCheckpoint = true
				cancelCtx, cancelRun := context.WithTimeout(context.Background(), 5*time.Second)
				_ = publisher.PublishCancel(cancelCtx, sessionID)
				cancelRun()
				err := errors.New("dry-run 异常请求最终提交检查点，已安全停止")
				coordinator.setIdleError(err)
				return nil, err
			}
			if platformCode == "toutiao" {
				requested, checkErr := toutiaoRecheckRequest(status.Events, sequence)
				if checkErr != nil || (requested && toutiaoRecheckApproved) {
					err := errors.New("头条系统二次预检事件无效，已在写入前停止")
					coordinator.setIdleError(err)
					return nil, err
				}
				if requested {
					if status.Status != "running" {
						err := errors.New("头条系统二次预检时任务状态已变化，已停止")
						coordinator.setIdleError(err)
						return nil, err
					}
					recheckCtx, recheckCancel := context.WithTimeout(ctx, 10*time.Second)
					recheckErr := runToutiaoRecheck(
						recheckCtx,
						func(checkCtx context.Context) (*api.InternalPreSubmitPreflightResponse, error) {
							return client.InternalPreSubmitPreflight(
								checkCtx, input.AccountID, api.InternalPreSubmitPreflightRequest{
									SessionID: session.ID, PlatformCode: platformCode,
									SampleTitle: sampleTitle,
								},
							)
						},
						func(ackCtx context.Context) error {
							return publisher.ToutiaoPreflightAck(ackCtx, sessionID)
						},
					)
					recheckCancel()
					if recheckErr != nil {
						coordinator.setIdleError(recheckErr)
						return nil, recheckErr
					}
					toutiaoRecheckApproved = true
				}
			}
			sequence = observeInternalDryRunEvents(result, status.Events, sequence)
			coordinator.update(func(view *PublishAgentView) {
				view.Active = status.Status == "running" || status.Status == "paused"
				view.PlatformCode = platformCode
				view.CurrentAgent = status.CurrentAgent
				view.CurrentStep = internalDryRunStep(status, result)
				view.ControlMode = status.ControlMode
				view.ProgressPercent = status.Progress
				view.Status = status.Status
				view.UpdatedAt = time.Now()
			})
			if status.Status == "failed" || status.Status == "cancelled" {
				if status.Status == "cancelled" {
					return finishInternalDryRunCancelled(coordinator, result), nil
				}
				message := "内部 dry-run 执行失败"
				if status.Result != nil && strings.TrimSpace(status.Result.ErrorDetail) != "" {
					message = status.Result.ErrorDetail
				}
				err := errors.New(message)
				coordinator.setIdleError(err)
				return nil, err
			}
			if status.Status != "success" {
				continue
			}
			if status.Result == nil || status.Result.PlatformPostID != "dry-run" {
				err := errors.New("dry-run 未返回安全完成标记，已拒绝通过")
				coordinator.setIdleError(err)
				return nil, err
			}
			if platformCode == "toutiao" && !toutiaoRecheckApproved {
				err := errors.New("头条系统二次预检缺失，已拒绝通过")
				coordinator.setIdleError(err)
				return nil, err
			}
			if !result.OpenedEditor {
				err := errors.New("dry-run 未观察到打开平台编辑器事件，已拒绝通过")
				coordinator.setIdleError(err)
				return nil, err
			}
			result.Status = "success"
			result.PlatformPostID = status.Result.PlatformPostID
			coordinator.finishView("success", "dry-run 已停在最终发布前", "")
			return result, nil
		}
	}
}

func toutiaoRecheckRequest(events []sidecar.PublishEvent, afterSequence uint64) (bool, error) {
	requested := false
	for _, event := range events {
		if event.Sequence <= afterSequence || event.EventType != "toutiao_system_recheck_requested" {
			continue
		}
		if requested || event.AgentName != "PreflightAgent" || event.Payload["code"] != "required" {
			return false, errors.New("invalid Toutiao preflight request")
		}
		requested = true
	}
	return requested, nil
}

func runToutiaoRecheck(
	ctx context.Context,
	check func(context.Context) (*api.InternalPreSubmitPreflightResponse, error),
	ack func(context.Context) error,
) error {
	result, err := check(ctx)
	if err != nil || !internalToutiaoSystemPreflightClear(result) {
		return errors.New("头条账号会话或占用二次预检未通过，已在写入前停止")
	}
	if err := ack(ctx); err != nil {
		return errors.New("头条系统二次预检确认失败，已在写入前停止")
	}
	return nil
}

func internalToutiaoSystemPreflightClear(result *api.InternalPreSubmitPreflightResponse) bool {
	return result != nil && result.Status == "clear" && result.Reason == "clear" &&
		result.SameTitleRecords == 0 && result.ActiveSessions == 0
}

func finishInternalDryRunCancelled(coordinator *PublishCoordinator, result *InternalDryRunResult) *InternalDryRunResult {
	result.Status = "cancelled"
	coordinator.finishView("cancelled", "模拟已取消，未进入最终提交", "")
	return result
}

func internalDryRunStep(status *sidecar.PublishStatus, result *InternalDryRunResult) string {
	step := status.CurrentStep
	if result == nil || !result.HumanActivity || result.HumanEventType == "" {
		return step
	}
	if status.ControlMode != "human_active" && status.ControlMode != "paused" && status.ControlMode != "resume_validating" {
		return step
	}
	return fmt.Sprintf("%s（最近人工事件：%s）", step, result.HumanEventType)
}

func observeInternalDryRunEvents(result *InternalDryRunResult, events []sidecar.PublishEvent, sequence uint64) uint64 {
	for _, event := range events {
		if event.Sequence > sequence {
			sequence = event.Sequence
		}
		if strings.Contains(event.CurrentStep, "打开平台编辑器") {
			result.OpenedEditor = true
		}
		if event.EventType == "human_activity" {
			result.HumanActivity = true
			result.HumanEventType = safeHumanEventType(event.Payload)
		}
		if event.EventType == "human_activity" && event.ControlMode == "agent" {
			result.ParallelHuman = true
		}
	}
	return sequence
}

func safeHumanEventType(payload map[string]any) string {
	value, _ := payload["type"].(string)
	switch value {
	case "pointerdown", "pointerup", "mousedown", "mouseup", "click", "submit",
		"keydown", "keypress", "keyup", "input", "change", "wheel", "touchstart", "touchend",
		"navigation", "page_created", "page_closed":
		return value
	default:
		return "other"
	}
}

func internalDryRunPlatformAllowed(platformCode string) bool {
	// The acceptance binary for this single-platform review must not open
	// another platform's editor, even if its older generic dry-run exists.
	if !regularPublishingEnabled && platformCode != "toutiao" {
		return false
	}
	switch platformCode {
	case "baijiahao", "toutiao", "zhihu", "csdn", "weixin_mp", "xiaohongshu",
		"smzdm", "qiehao", "douyin", "douyin_article", "jianshu", "sohu",
		"netease", "bilibili", "taojianghu", "eastmoney", "topnews", "lieju", "yidian", "tonghuashun":
		return true
	default:
		return false
	}
}

func internalToutiaoSampleTitle(sessionID string) string {
	digest := sha256.Sum256([]byte(sessionID))
	return internalToutiaoSamplePrefix + hex.EncodeToString(digest[:12])
}

// attachInternalDryRunFixture makes a neutral, local image rather than using
// customer content. The native process owns this file and the sidecar checks
// its hash before either a cover or inline upload; no external image is read.
func attachInternalDryRunFixture(params *sidecar.PublishStartParams) (string, error) {
	directory, err := os.MkdirTemp("", "geo-desktop-dry-run-")
	if err != nil {
		return "", err
	}
	cleanup := func(cause error) (string, error) {
		_ = os.RemoveAll(directory)
		return "", cause
	}
	path := filepath.Join(directory, "desktop-dry-run.jpg")
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return cleanup(err)
	}
	canvas := image.NewRGBA(image.Rect(0, 0, 1200, 800))
	draw.Draw(canvas, canvas.Bounds(), &image.Uniform{C: color.RGBA{R: 234, G: 242, B: 249, A: 255}}, image.Point{}, draw.Src)
	draw.Draw(canvas, image.Rect(80, 80, 1120, 720), &image.Uniform{C: color.RGBA{R: 84, G: 132, B: 171, A: 255}}, image.Point{}, draw.Src)
	draw.Draw(canvas, image.Rect(120, 120, 1080, 680), &image.Uniform{C: color.RGBA{R: 250, G: 250, B: 250, A: 255}}, image.Point{}, draw.Src)
	if err := jpeg.Encode(file, canvas, &jpeg.Options{Quality: 88}); err != nil {
		_ = file.Close()
		return cleanup(err)
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		return cleanup(err)
	}
	if err := file.Close(); err != nil {
		return cleanup(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return cleanup(err)
	}
	const sourceRef = "geo-desktop-dry-run-image"
	params.Article.CoverLocalPath = path
	params.Article.InlineImages[sourceRef] = path
	params.Article.Content += "\n\n![桌面安全联调示意图](" + sourceRef + ")"
	params.Assets = []sidecar.PublishAsset{{
		ID: "desktop-dry-run-image", Kind: "cover", Path: path,
		SHA256: fmt.Sprintf("%x", sha256.Sum256(data)), Size: int64(len(data)), SourceRef: sourceRef,
	}}
	return directory, nil
}

func newInternalDryRunParams(accountID int64, sessionID, platformCode string, bundle api.BundleV2) sidecar.PublishStartParams {
	return sidecar.PublishStartParams{
		SessionID:    sessionID,
		PlatformCode: platformCode,
		Account: sidecar.PublishAccount{
			ID:              accountID,
			PlatformCode:    platformCode,
			Cookies:         sidecar.BundleFromAPI(bundle),
			ExtraConfig:     map[string]string{},
			SensitiveConfig: map[string]string{},
		},
		Article: sidecar.PublishArticle{
			ID:           9000000000000001,
			Title:        internalDryRunSampleTitle,
			Content:      "## 桌面发布安全联调\n\n这是一份仅用于验证桌面发布 Agent 的临时草稿。\n\n**本次联调只检查编辑器、人工介入和恢复机制，不会点击最终发布按钮。**\n\n联调完成后可在平台草稿箱中自行删除这份草稿。",
			Summary:      "桌面发布安全 dry-run，不会正式发布。",
			Keywords:     []string{"桌面发布", "安全联调"},
			InlineImages: map[string]string{},
		},
		DryRun:           true,
		HumanControlMode: "parallel",
	}
}
