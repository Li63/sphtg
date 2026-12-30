//go:build desktopacceptance

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/yuanxujie/geo-system/desktop-login/internal/api"
	"github.com/yuanxujie/geo-system/desktop-login/internal/sidecar"
)

type TargetArticleDryRunInput struct {
	AccountID          int64 `json:"account_id"`
	ArticleID          int64 `json:"article_id"`
	DeclareAIGenerated bool  `json:"declare_ai_generated"`
}

type TargetArticleDryRunResult struct {
	RunID                            string                         `json:"run_id"`
	ArticleID                        int64                          `json:"article_id"`
	PlatformCode                     string                         `json:"platform_code"`
	Status                           string                         `json:"status"`
	OpenedEditor                     bool                           `json:"opened_editor"`
	FinalCheckpoint                  bool                           `json:"final_checkpoint"`
	PlatformPostID                   string                         `json:"platform_post_id"`
	SnapshotDigest                   string                         `json:"snapshot_digest"`
	FailureStage                     string                         `json:"failure_stage,omitempty"`
	CSDNContinuityDiagnostic         *CSDNContinuityDiagnostic      `json:"csdn_continuity_diagnostic,omitempty"`
	BootstrapNavigationDiagnostic    *BootstrapNavigationDiagnostic `json:"bootstrap_navigation_diagnostic,omitempty"`
	BootstrapFirstRejectedNavigation *BootstrapNavigationDiagnostic `json:"bootstrap_first_rejected_navigation,omitempty"`
	BootstrapFirstHumanActivity      *BootstrapFirstHumanActivity   `json:"bootstrap_first_human_activity,omitempty"`
	navigationTrace                  *baijiahaoNavigationTrace
}

// CSDNContinuityDiagnostic contains fixed categories only. Never copy a raw
// sidecar payload, cookie key/value, or page text into this result.
type CSDNContinuityDiagnostic struct {
	CredentialPairComplete bool   `json:"credential_pair_complete"`
	ComparisonMode         string `json:"comparison_mode"`
	FailureClass           string `json:"failure_class"`
}

// RunTargetArticleDryRun uses a signed server preparation for real article
// content. Acceptance binaries cannot claim regular publish records.
func (a *App) RunTargetArticleDryRun(input TargetArticleDryRunInput) (out *TargetArticleDryRunResult, retErr error) {
	if !targetArticleDryRunEnabled {
		return nil, errors.New("本次单平台验收包不允许目标文章联调")
	}
	if input.AccountID <= 0 || input.ArticleID <= 0 {
		return nil, errors.New("请选择有效的账号和目标文章 ID")
	}
	a.launchMu.Lock()
	defer a.launchMu.Unlock()
	if a.hasActiveSession() || a.publishTaskActive() {
		return nil, errors.New("请先结束当前平台会话或桌面任务")
	}
	browser := a.currentBrowser()
	if !browser.Available || strings.TrimSpace(browser.ExecutablePath) == "" {
		return nil, errors.New("未检测到 Google Chrome，请先下载安装")
	}
	publisher, ok := a.sidecar.(publishSidecar)
	if !ok {
		return nil, errors.New("桌面发布 sidecar 不支持 dry-run")
	}
	if err := publisher.SetBrowserPath(browser.ExecutablePath); err != nil {
		return nil, err
	}
	coordinator := a.publisher
	if coordinator == nil {
		return nil, errors.New("桌面发布协调器尚未启动")
	}
	coordinator.Stop()
	coordinator.update(func(view *PublishAgentView) {
		*view = PublishAgentView{Active: true, CurrentAgent: "PreflightAgent", CurrentStep: "准备目标文章 dry-run", ControlMode: "agent", ProgressPercent: 1, Status: "running", UpdatedAt: time.Now()}
	})
	defer finishTargetDryRun(coordinator, input, &out, &retErr)
	client, err := a.client()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(a.context(), internalDryRunTimeout)
	defer cancel()
	prepared, err := client.PrepareDesktopDryRun(ctx, api.DesktopDryRunRequest{
		AccountID: input.AccountID, ArticleID: input.ArticleID, DeclareAIGenerated: input.DeclareAIGenerated,
	})
	if err != nil {
		return nil, targetDryRunPreparationError(err)
	}
	runID := prepared.RunID
	task := &prepared.Task
	if runID == "" {
		return nil, errors.New("服务端 dry-run 未返回运行 ID")
	}
	completion := api.DesktopDryRunCompleteRequest{Status: "failed"}
	defer func() {
		if errors.Is(retErr, context.Canceled) {
			completion.Status = "cancelled"
		}
		completeCtx, completeCancel := context.WithTimeout(context.Background(), 15*time.Second)
		_, completeErr := client.CompleteDesktopDryRun(completeCtx, runID, completion)
		completeCancel()
		if completeErr != nil && completion.Status == "passed" {
			out = nil
			retErr = fmt.Errorf("目标文章 dry-run 未能登记通过证据: %w", completeErr)
		}
	}()
	if task.RecordID != 0 || task.AttemptID != runID || task.LeaseID != "" ||
		task.CheckpointChallenge != "" || task.Article.ID != input.ArticleID || task.Account.ID != input.AccountID ||
		task.PlatformCode == "" || task.PlatformCode != task.Account.PlatformCode ||
		task.DeclareAIGenerated != input.DeclareAIGenerated || strings.TrimSpace(prepared.SnapshotDigest) == "" ||
		time.Until(prepared.ExpiresAt) <= 0 {
		return nil, errors.New("服务端 dry-run 任务身份或安全边界无效")
	}
	if !internalDryRunPlatformAllowed(task.PlatformCode) {
		return nil, errors.New("当前内部验收入口不支持该自媒体平台")
	}
	root, err := publishAssetRoot()
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(root, 0o700); err != nil {
		return nil, err
	}
	directory, err := os.MkdirTemp(root, "task-dry-run-")
	if err != nil {
		return nil, err
	}
	defer coordinator.removeTaskAssetDir(directory)
	article, assets, err := coordinator.prepareDryRunAssets(ctx, runID, task, directory)
	if err != nil {
		return nil, err
	}
	params := sidecar.PublishStartParams{
		SessionID: runID, PlatformCode: task.PlatformCode, TaskChallenge: "", DryRun: true,
		HumanControlMode: "parallel", DeclareAIGenerated: task.DeclareAIGenerated,
		Account: publishAccountFromTask(task.Account),
		Article: article, Assets: assets,
	}
	if task.ScheduledAt != nil {
		params.ScheduleAt = task.ScheduledAt.UTC().Format(time.RFC3339)
	}
	startCtx, startCancel := context.WithTimeout(ctx, 30*time.Second)
	_, err = publisher.PublishStart(startCtx, params)
	startCancel()
	params.Account = sidecar.PublishAccount{}
	defer func() {
		if retErr != nil && out != nil && out.PlatformCode == "zhihu" && out.FailureStage != "" {
			_ = persistZhihuBodyFailureStage(out.FailureStage)
		}
		closeTargetDryRunSession(publisher, runID, retErr, out, persistBaijiahaoFirstRejection, persistBaijiahaoNavigationTrace)
	}()
	if err != nil {
		return nil, err
	}
	if err := coordinator.attachLocalTaskControl(runID, cancel); err != nil {
		return nil, err
	}
	defer coordinator.detachLocalTaskControl(runID)
	out = &TargetArticleDryRunResult{RunID: runID, ArticleID: input.ArticleID, PlatformCode: task.PlatformCode, Status: "running", SnapshotDigest: prepared.SnapshotDigest}
	var sequence uint64
	lastHumanEventType := ""
	statusFailures := 0
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	captureOnCancel := func() {
		readCtx, readCancel := context.WithTimeout(context.Background(), time.Second)
		captureCancelledTargetDryRunDiagnostic(readCtx, publisher, runID, sequence, out)
		readCancel()
	}
	for {
		select {
		case <-ctx.Done():
			if errors.Is(ctx.Err(), context.Canceled) {
				captureOnCancel()
			}
			return out, ctx.Err()
		case <-ticker.C:
			statusCtx, statusCancel := context.WithTimeout(ctx, 10*time.Second)
			status, statusErr := publisher.PublishStatus(statusCtx, runID, sequence)
			statusCancel()
			if statusErr != nil {
				if ctx.Err() != nil {
					if errors.Is(ctx.Err(), context.Canceled) {
						captureOnCancel()
					}
					return out, ctx.Err()
				}
				statusFailures++
				if statusFailures >= internalDryRunMaxStatusFailures {
					return nil, errors.New("桌面发布 sidecar 连接中断，dry-run 已安全停止")
				}
				continue
			}
			statusFailures = 0
			if status.CheckpointRequested {
				completion.CheckpointRequested = true
				return nil, errors.New("dry-run 异常请求最终提交检查点，已安全停止")
			}
			sequence, completion.OpenedEditor, lastHumanEventType = observeTargetDryRunEvents(sequence, completion.OpenedEditor, lastHumanEventType, status.Events)
			out.OpenedEditor = completion.OpenedEditor
			out.BootstrapNavigationDiagnostic = observeBootstrapNavigationDiagnostic(out.BootstrapNavigationDiagnostic, task.PlatformCode, status.Events)
			out.BootstrapFirstRejectedNavigation = observeBootstrapFirstRejectedNavigation(out.BootstrapFirstRejectedNavigation, task.PlatformCode, status.Events)
			out.navigationTrace = observeBaijiahaoNavigationTrace(out.navigationTrace, task.PlatformCode, status.Events)
			out.FailureStage = observeZhihuBodyFailureStage(out.FailureStage, task.PlatformCode, status.Events)
			out.CSDNContinuityDiagnostic = observeCSDNContinuityDiagnostic(out.CSDNContinuityDiagnostic, task.PlatformCode, status.Events)
			out.BootstrapFirstHumanActivity = observeBootstrapFirstHumanActivity(out.BootstrapFirstHumanActivity, task.PlatformCode, status.Events)
			coordinator.update(func(view *PublishAgentView) {
				view.Active = status.Status == "running" || status.Status == "paused"
				view.PlatformCode = task.PlatformCode
				view.CurrentAgent = status.CurrentAgent
				view.CurrentStep = targetDryRunStep(status, lastHumanEventType, task.PlatformCode, out.BootstrapNavigationDiagnostic)
				if task.PlatformCode == "csdn" && out.CSDNContinuityDiagnostic != nil {
					view.CurrentStep += "；" + csdnContinuityStep(out.CSDNContinuityDiagnostic)
				}
				if task.PlatformCode == "baijiahao" && (status.ControlMode == "human_active" || status.ControlMode == "paused" || status.ControlMode == "resume_validating") {
					view.CurrentStep += "；" + bootstrapFirstRejectedStep(out.BootstrapFirstRejectedNavigation)
					view.CurrentStep += "；" + bootstrapFirstHumanStep(out.BootstrapFirstHumanActivity)
				}
				view.ControlMode = status.ControlMode
				view.ProgressPercent = status.Progress
				view.Status = status.Status
				view.UpdatedAt = time.Now()
			})
			if status.Status == "failed" || status.Status == "cancelled" {
				if status.Status == "cancelled" {
					return out, context.Canceled
				}
				out.Status = "failed"
				failure := targetDryRunFailure(*status)
				if task.PlatformCode == "csdn" && out.CSDNContinuityDiagnostic != nil {
					failure = fmt.Errorf("%w；%s", failure, csdnContinuityStep(out.CSDNContinuityDiagnostic))
				}
				return out, failure
			}
			if status.Status != "success" {
				continue
			}
			if status.Result == nil || status.Result.PlatformPostID != "dry-run" || !completion.OpenedEditor {
				return nil, errors.New("dry-run 缺少安全完成标记或编辑器就绪事件")
			}
			completion.Status = "passed"
			completion.PlatformPostID = "dry-run"
			out.Status = "passed"
			out.PlatformPostID = "dry-run"
			coordinator.finishView("success", "目标文章 dry-run 已停在最终发布前", "")
			return out, nil
		}
	}
}

// A preparation conflict happens before a browser session is opened. Keep its
// remediation distinct from a failed browser dry-run or a publish retry.
func targetDryRunPreparationError(err error) error {
	var response *api.ResponseError
	if errors.As(err, &response) && response.Code == "dry_run_conflict" {
		return fmt.Errorf("目标文章 dry-run 在准备阶段被服务端安全拦截。该账号文章可能已有正式发文记录，或验收状态、发布输入发生冲突；请先核对记录和平台草稿，由管理员按同记录审计恢复流程处理。不要重复点击、新建同文记录或直接发布：%w", err)
	}
	return err
}

func finishTargetDryRun(coordinator *PublishCoordinator, input TargetArticleDryRunInput, out **TargetArticleDryRunResult, retErr *error) {
	if errors.Is(*retErr, context.Canceled) {
		if *out == nil {
			*out = &TargetArticleDryRunResult{ArticleID: input.ArticleID}
		}
		(*out).Status = "cancelled"
		step := "模拟已取消，未进入最终提交"
		if (*out).PlatformCode == "baijiahao" {
			step += "；" + bootstrapDiagnosticStep((*out).BootstrapNavigationDiagnostic)
			step += "；" + bootstrapFirstRejectedStep((*out).BootstrapFirstRejectedNavigation)
			step += "；" + bootstrapFirstHumanStep((*out).BootstrapFirstHumanActivity)
		}
		coordinator.finishView("cancelled", step, "")
		*retErr = nil
		return
	}
	if *retErr != nil {
		coordinator.setIdleError(*retErr)
	}
}

func targetDryRunFailure(status sidecar.PublishStatus) error {
	if status.Status == "cancelled" {
		return errors.New("目标文章 dry-run 已取消")
	}
	if status.Result != nil {
		code := strings.TrimSpace(status.Result.ErrorCode)
		detail := strings.TrimSpace(status.Result.ErrorDetail)
		if code != "" && detail != "" {
			return fmt.Errorf("目标文章 dry-run 失败（%s）：%s", code, detail)
		}
		if detail != "" {
			return fmt.Errorf("目标文章 dry-run 失败：%s", detail)
		}
		if code != "" {
			return fmt.Errorf("目标文章 dry-run 失败（%s）", code)
		}
	}
	return errors.New("目标文章 dry-run 执行失败")
}

func targetDryRunStep(status *sidecar.PublishStatus, humanEventType, platformCode string, diagnostic *BootstrapNavigationDiagnostic) string {
	if status.ControlMode != "human_active" && status.ControlMode != "paused" && status.ControlMode != "resume_validating" {
		return status.CurrentStep
	}
	step := status.CurrentStep
	if platformCode == "baijiahao" {
		step = "模拟已暂停"
	}
	if humanEventType != "" {
		step += fmt.Sprintf("（最近人工事件：%s）", humanEventType)
	}
	if platformCode == "baijiahao" {
		step += "；" + bootstrapDiagnosticStep(diagnostic)
	}
	return step
}

func observeCSDNContinuityDiagnostic(previous *CSDNContinuityDiagnostic, platformCode string, events []sidecar.PublishEvent) *CSDNContinuityDiagnostic {
	if platformCode != "csdn" {
		return previous
	}
	for _, event := range events {
		if event.EventType != "csdn_continuity_diagnostic" || event.AgentName != "PreflightAgent" || len(event.Payload) != 3 {
			continue
		}
		complete, okComplete := event.Payload["credentialPairComplete"].(bool)
		mode, okMode := event.Payload["comparisonMode"].(string)
		failure, okFailure := event.Payload["failureClass"].(string)
		if !okComplete || !okMode || !okFailure ||
			(complete && mode != "identity_pair") || (!complete && mode != "full_snapshot") {
			continue
		}
		switch failure {
		case "not_checked", "none", "cookie", "identity", "page":
			previous = &CSDNContinuityDiagnostic{
				CredentialPairComplete: complete,
				ComparisonMode:         mode,
				FailureClass:           failure,
			}
		}
	}
	return previous
}

func csdnContinuityStep(diagnostic *CSDNContinuityDiagnostic) string {
	if diagnostic == nil {
		return "CSDN 登录态诊断不可用"
	}
	pair := "身份凭据配对不完整"
	mode := "完整快照校验"
	if diagnostic.CredentialPairComplete && diagnostic.ComparisonMode == "identity_pair" {
		pair = "身份凭据配对完整"
		mode = "身份键校验"
	}
	result := map[string]string{
		"not_checked": "尚未校验",
		"none":        "校验通过",
		"cookie":      "Cookie 连续性失败",
		"identity":    "身份连续性失败",
		"page":        "页面校验失败",
	}[diagnostic.FailureClass]
	if result == "" {
		result = "诊断类别不可用"
	}
	return "CSDN 登录态诊断：" + pair + "、" + mode + "、" + result
}

func observeTargetDryRunEvents(sequence uint64, ready bool, humanEventType string, events []sidecar.PublishEvent) (uint64, bool, string) {
	for _, event := range events {
		if event.Sequence > sequence {
			sequence = event.Sequence
		}
		if event.EventType == "editor_ready" {
			ready = true
		}
		if event.EventType == "human_activity" {
			humanEventType = safeHumanEventType(event.Payload)
		}
	}
	return sequence, ready, humanEventType
}
