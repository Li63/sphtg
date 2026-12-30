package selfmedia

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"go.uber.org/zap"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/yuanxujie/geo-system/internal/domain/article"
	"github.com/yuanxujie/geo-system/internal/domain/platform"
	"github.com/yuanxujie/geo-system/internal/domain/publish"
)

type acceptancePublishAttempt struct {
	ID           int64  `gorm:"primaryKey"`
	TenantID     int64  `gorm:"not null"`
	PlatformCode string `gorm:"size:40;not null"`
	AccountID    int64  `gorm:"not null"`
	ArticleID    int64  `gorm:"not null"`
	RecordID     int64  `gorm:"not null"`
	Status       string `gorm:"size:20;not null"`
	CreatedBy    int64  `gorm:"not null"`
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

func (acceptancePublishAttempt) TableName() string { return "selfmedia_acceptance_attempts" }

func acceptancePublishAllowed(_ string) bool {
	// The legacy endpoint cannot name a pre-existing rollout canary record, so
	// no platform may use it for a real submit.
	return false
}

func acceptanceDeclareAIGenerated(platformCode string, requested bool) bool {
	// 一点号本轮验收文章必须明确声明 AI 生成；门户参数只能收紧，不能关闭。
	return requested || platformCode == "yidian"
}

// AcceptancePublishInput 是待开放平台的一次性真站验收请求。它只用于平台 Enabled=false
// 阶段，正式开放后必须走 Dispatch/后台队列，不能继续绕过平台开放门禁。
type AcceptancePublishInput struct {
	TenantID           int64
	UserID             int64
	AccountID          int64
	ArticleID          int64
	DeclareAIGenerated bool
	// RetryPreSubmit 仅允许人工再次确认后恢复“最终提交步骤从未开始”的同一条验收
	// 记录；不会创建第二条记录，也不能恢复 unknown/已点击提交的记录。
	RetryPreSubmit bool
}

// AcceptancePublishResult 只返回发布凭证和本地记录状态，不包含账号配置、Cookie 或代理。
type AcceptancePublishResult struct {
	RecordID       int64  `json:"record_id"`
	PlatformCode   string `json:"platform_code"`
	PlatformName   string `json:"platform_name"`
	AccountID      int64  `json:"account_id"`
	ArticleID      int64  `json:"article_id"`
	Status         string `json:"status"`
	PlatformPostID string `json:"platform_post_id,omitempty"`
	PublishedURL   string `json:"published_url,omitempty"`
	PreviewURL     string `json:"preview_url,omitempty"`
	ErrorCode      string `json:"error_code,omitempty"`
	ErrorMessage   string `json:"error_message,omitempty"`
}

// AcceptancePublishAccount 为尚未开放的平台执行一次受控真发验收：先落 running 记录，再
// 调浏览器执行器。记录一经创建就形成硬幂等占位；失败或结果未知均保留 failed 记录，绝不
// 自动重试或失败转投。当前只放行已经完成 dry-run 验收的列举网和一点号。
func (s *Service) AcceptancePublishAccount(ctx context.Context, in AcceptancePublishInput) (*AcceptancePublishResult, error) {
	if in.TenantID <= 0 || in.UserID <= 0 || in.AccountID <= 0 || in.ArticleID <= 0 {
		return nil, errors.New("tenant_id、user_id、account_id、article_id 必须为正数")
	}
	// This legacy request creates its publish record and immediately starts the
	// browser, so an operator cannot pre-authorize the exact durable record ID
	// required by the rollout canary contract. Keeping the endpoint available
	// for real submission would therefore bypass a disabled rollout phase. Real
	// canaries must be created through the normal queue, configured with their
	// exact account+record IDs, and admitted by the checkpoint-time gate.
	return nil, fmt.Errorf("%w: 旧版真站验收入口无法绑定精确灰度记录，已禁用真实提交；请使用 dry-run 或普通发布队列的单记录 Canary", ErrPlatformDisabled)

	acc, err := s.accounts.GetForPublish(in.TenantID, in.AccountID)
	if err != nil {
		return nil, fmt.Errorf("账号不可用: %w", err)
	}
	spec, ok := Get(acc.PlatformCode)
	if !ok || spec.Enabled || !spec.CanLogin() || !spec.PythonOnly {
		return nil, fmt.Errorf("%w: %s", ErrPlatformDisabled, acc.PlatformCode)
	}
	if !acceptancePublishAllowed(spec.Code) {
		return nil, fmt.Errorf("%w: 平台 %s 尚未开放真实验收", platform.ErrUnsupported, spec.Code)
	}
	in.DeclareAIGenerated = acceptanceDeclareAIGenerated(spec.Code, in.DeclareAIGenerated)
	// A real acceptance submission is authorized only for the exact account,
	// article and declaration behavior that recently passed the configured safe
	// dry-run. A successful probe for another article/account cannot be borrowed.
	configuredTarget, configured := s.safeProbeTargets()[spec.Code]
	requestedTarget := safeProbeTarget{
		TenantID: in.TenantID, AccountID: in.AccountID, ArticleID: in.ArticleID,
		DeclareAI: in.DeclareAIGenerated,
	}
	requestedTarget, snapshotErr := s.currentSafeProbeTarget(spec.Code, requestedTarget)
	if snapshotErr != nil {
		return nil, fmt.Errorf("%w: 当前发布快照无法与安全 dry-run 核对", platform.ErrPlatformDown)
	}
	probeOutcome, probeFound, probeErr := s.safeProbeOutcomeForPlatform(spec.Code)
	if probeErr != nil {
		return nil, fmt.Errorf("%w: 安全 dry-run 结果当前不可判定", platform.ErrPlatformDown)
	}
	probeFresh := 2 * s.safeProbeInterval()
	probeNow := time.Now()
	if !configured || !safeProbeTargetMatches(configuredTarget, requestedTarget) ||
		!probeFound || probeOutcome.Status != "passed" || !probeOutcome.matchesTarget(requestedTarget) ||
		probeOutcome.CheckedAt.IsZero() || probeOutcome.CheckedAt.After(probeNow) ||
		probeOutcome.CheckedAt.Before(probeNow.Add(-probeFresh)) {
		return nil, fmt.Errorf("%w: 当前账号和文章尚未通过近期安全 dry-run", platform.ErrPlatformDown)
	}
	// 真实验收仍然会执行不可逆的最终提交，不能绕过与普通线上、桌面发布
	// 共用的平台故障门禁。这里在创建 running 记录之前检查，避免已知的
	// 编辑器/控件事故继续消耗验收账号；门禁查询本身异常时同样 fail closed。
	circuitOpen, circuitErr := s.platformFailureCircuitOpen(publish.Record{
		TenantID: in.TenantID, PlatformCode: spec.Code, AccountID: in.AccountID,
	})
	if circuitErr != nil {
		return nil, fmt.Errorf("%w: 平台故障门禁当前不可判定", platform.ErrPlatformDown)
	}
	if circuitOpen {
		return nil, fmt.Errorf("%w: 平台适配异常或安全探针失败，真实验收已暂停", platform.ErrPlatformDown)
	}
	if s.pyClient == nil || s.engineRouter == nil || !s.engineRouter.PythonHealthy() {
		return nil, fmt.Errorf("%w: Python 浏览器引擎当前不可用", platform.ErrPlatformDown)
	}

	publicConfig, sensitiveConfig, err := s.accountPublishConfig(acc)
	if err != nil {
		return nil, err
	}
	publishConfig := mergeAccountPublishConfig(publicConfig, sensitiveConfig)
	if reasons := spec.ValidateAccountConfig(publishConfig); len(reasons) > 0 {
		return nil, fmt.Errorf("%w: %s", platform.ErrContentRejected, strings.Join(reasons, ";"))
	}
	art, err := s.articles.Get(in.TenantID, in.ArticleID)
	if err != nil {
		return nil, fmt.Errorf("文章不可用: %w", err)
	}
	if art.Status != article.StatusApproved && art.Status != article.StatusPublished {
		return nil, fmt.Errorf("%w: 文章必须为已审核或已发布状态", platform.ErrContentRejected)
	}
	title := strings.TrimSpace(art.Title)
	content := articleContent(art)
	if hasUnresolvedInlinePlaceholder(content, art.ContentMD) {
		return nil, fmt.Errorf("%w: 正文配图仍在生成或生成失败，请更换配图已完成的文章", platform.ErrContentRejected)
	}
	cover := strings.TrimSpace(art.CoverURL)
	if reasons := spec.ValidateForAccount(title, content, cover, len(extractImageURLs(content)) > 0, publishConfig); len(reasons) > 0 {
		return nil, fmt.Errorf("%w: %s", platform.ErrContentRejected, strings.Join(reasons, ";"))
	}

	// 同一文章+账号只允许一条验收记录，包括 failed；状态未知时也不能再次提交。
	var existing publish.Record
	dupErr := s.db.
		Where("tenant_id = ? AND article_id = ? AND account_id = ?", in.TenantID, in.ArticleID, in.AccountID).
		Order("id DESC").First(&existing).Error
	if dupErr == nil {
		if in.RetryPreSubmit {
			resumed, resumeErr := s.resumeAcceptanceBeforeSubmit(in, spec, &existing)
			if resumeErr == nil {
				return s.executeAcceptancePublish(spec, resumed)
			}
		}
		return &AcceptancePublishResult{
			RecordID: existing.ID, PlatformCode: spec.Code, PlatformName: spec.Name,
			AccountID: in.AccountID, ArticleID: in.ArticleID, Status: existing.Status,
		}, fmt.Errorf("该文章在此账号已有发布记录 #%d，禁止重复提交", existing.ID)
	}
	if !errors.Is(dupErr, gorm.ErrRecordNotFound) {
		return nil, fmt.Errorf("发布幂等检查失败: %w", dupErr)
	}

	extra, _ := json.Marshal(recordExtra{
		Kind: "selfmedia", AccountName: acc.AccountName, PlatformName: spec.Name,
		CurrentStep: "真实验收发布中", StepHistory: []string{"真实验收发布中"}, Acceptance: true,
	})
	rec := &publish.Record{
		TenantID: in.TenantID, ArticleID: in.ArticleID, PlatformCode: spec.Code,
		AccountID: in.AccountID, Mode: publish.ModeManual, Status: publish.StatusRunning, ExecutionChannel: publish.ExecutionOnline,
		ExecutorRevision: s.onlineExecutorRevision(),
		ReviewStatus:     publish.ReviewAutoApproved, DeclareAIGenerated: in.DeclareAIGenerated,
		Extra: extra, CreatedBy: in.UserID,
	}
	// 账号行锁把“检查占用→创建 running”收成一个临界区；独立 attempt 唯一键则永久
	// 记住这个目标已经尝试过，即使最终 failed 也不会释放槽。
	createErr := s.db.Transaction(func(tx *gorm.DB) error {
		var lockedID int64
		if err := tx.Table("platform_accounts").Clauses(clause.Locking{Strength: "UPDATE"}).
			Select("id").Where("id = ? AND tenant_id = ?", in.AccountID, acc.TenantID).
			Scan(&lockedID).Error; err != nil {
			return err
		}
		if lockedID == 0 {
			return ErrNotFound
		}
		if err := expireStaleAccountBrowserLeasesTx(tx, in.AccountID, time.Now()); err != nil {
			return err
		}
		busy, err := accountBrowserBusyTx(tx, in.AccountID)
		if err != nil {
			return err
		}
		if busy {
			return ErrAccountPublishing
		}
		var queued int64
		if err := tx.Model(&publish.Record{}).
			Where("account_id = ? AND status = ?", in.AccountID, publish.StatusPending).
			Count(&queued).Error; err != nil {
			return err
		}
		if queued > 0 {
			return ErrAccountPublishing
		}
		if acc.DailyPublishLimit > 0 {
			var todayN int64
			if err := tx.Model(&publish.Record{}).
				Where("account_id = ? AND platform_code IN ? AND status IN ? AND created_at >= ?",
					in.AccountID, AllCodes(), activeDedupStatuses, startOfTodayBeijing()).
				Count(&todayN).Error; err != nil {
				return err
			}
			if todayN >= int64(acc.DailyPublishLimit) {
				return fmt.Errorf("该账号今日发布已达上限(%d 篇)", acc.DailyPublishLimit)
			}
		}
		if err := tx.Create(rec).Error; err != nil {
			return err
		}
		return tx.Create(&acceptancePublishAttempt{
			TenantID: in.TenantID, PlatformCode: spec.Code, AccountID: in.AccountID,
			ArticleID: in.ArticleID, RecordID: rec.ID, Status: publish.StatusRunning, CreatedBy: in.UserID,
		}).Error
	})
	if createErr != nil {
		// 唯一键冲突时读取既有永久凭证；不把底层数据库错误或约束名暴露给门户。
		if previous, findErr := s.acceptanceAttemptResult(in.TenantID, spec, in.AccountID, in.ArticleID); findErr == nil {
			return previous, fmt.Errorf("该文章在此账号已执行过一次真实验收（记录 #%d），禁止重复提交", previous.RecordID)
		}
		if errors.Is(createErr, ErrAccountPublishing) || errors.Is(createErr, ErrNotFound) {
			return nil, createErr
		}
		return nil, errors.New("创建真实验收发布凭证失败")
	}

	return s.executeAcceptancePublish(spec, rec)
}

func (s *Service) executeAcceptancePublish(spec Spec, rec *publish.Record) (*AcceptancePublishResult, error) {
	// 与请求断开脱钩：一旦平台提交开始，继续收敛到明确本地终态。验收发布也必须
	// 经过与队列 worker 相同的硬看门狗；HTTP ctx 超时不能证明 Python/浏览器已停止。
	runErr := s.runAcceptancePublishWithWatchdog(spec, rec, workerHardTimeout)
	var final publish.Record
	if err := s.db.Where("id = ? AND tenant_id = ?", rec.ID, rec.TenantID).First(&final).Error; err != nil {
		return nil, errors.New("读取真实验收发布结果失败，凭证已锁定且禁止重试")
	}
	_ = s.db.Model(&acceptancePublishAttempt{}).Where("record_id = ?", rec.ID).Update("status", final.Status).Error
	var finalExtra recordExtra
	_ = json.Unmarshal(final.Extra, &finalExtra)
	result := &AcceptancePublishResult{
		RecordID: final.ID, PlatformCode: spec.Code, PlatformName: spec.Name,
		AccountID: final.AccountID, ArticleID: final.ArticleID, Status: final.Status,
		PlatformPostID: final.PlatformPostID, PublishedURL: final.PublishedURL,
		PreviewURL: finalExtra.PreviewURL, ErrorCode: final.ErrorCode, ErrorMessage: final.ErrorMessage,
	}
	if final.Status != publish.StatusSuccess && final.Status != publish.StatusFailed {
		return result, fmt.Errorf("%w: 本地终态写入失败，禁止自动重试", platform.ErrUnknown)
	}
	if runErr != nil && final.Status == publish.StatusFailed {
		return result, runErr
	}
	platformResult := platform.PublishResult{
		PlatformPostID: final.PlatformPostID, URL: final.PublishedURL, PreviewURL: finalExtra.PreviewURL,
		SubmissionReceipt:    finalExtra.SubmissionReceipt,
		NavigationTargetKind: finalExtra.NavigationTargetKind,
		NavigationPageSource: finalExtra.NavigationPageSource,
	}
	if final.Status != publish.StatusSuccess || !validatedOnlinePublishSuccessReceipt(platformResult) {
		return result, fmt.Errorf("%w: 未获得最终发布点击完成回执", platform.ErrUnknown)
	}
	return result, nil
}

// runAcceptancePublishWithWatchdog prevents an acceptance request from
// returning and releasing the account while its browser worker may still be
// alive. A watchdog win atomically abandons the late failure path, closes the
// tracked page and persists failure plus a non-expiring account guard before
// returning to the caller.
func (s *Service) runAcceptancePublishWithWatchdog(spec Spec, rec *publish.Record, hardTimeout time.Duration) error {
	workCtx, workCancel := context.WithCancel(context.Background())
	defer workCancel()
	done := make(chan error, 1)
	go func() {
		var runErr error
		defer func() {
			if recovered := recover(); recovered != nil {
				s.log.Error("selfmedia acceptance publish panic recovered",
					zap.String("event", recoveredPanicEvent),
					zap.String("panic_type", recoveredPanicType(recovered)),
					zap.Int64("record_id", rec.ID))
				runErr = errors.New(publishWorkerPanicMessage)
				s.failRecordFromWorker(rec.ID, runErr, rec.AttemptID)
			}
			done <- runErr
		}()
		publishCtx, cancel := context.WithTimeout(workCtx, publishTimeout)
		defer cancel()
		runErr = s.runPublishWithPolicy(publishCtx, rec, true)
		if runErr != nil {
			runErr = safeAcceptanceError(spec, runErr)
			s.failRecordFromWorker(rec.ID, runErr, rec.AttemptID)
		}
	}()

	timer := time.NewTimer(hardTimeout)
	defer timer.Stop()
	select {
	case runErr := <-done:
		return runErr
	case <-timer.C:
		// Prefer a completion that raced with the timer in the same scheduler
		// turn. Otherwise the watchdog owns all later failure transitions.
		select {
		case runErr := <-done:
			return runErr
		default:
		}
		s.markWorkerAbandoned(rec.ID, rec.AttemptID)
		select {
		case runErr := <-done:
			safe, err := s.hardTimeoutWorkerReachedSafeTerminal(rec.ID, rec.AttemptID)
			if err == nil && safe {
				s.clearWorkerAbandoned(rec.ID, rec.AttemptID)
				return runErr
			}
		default:
		}
		workCancel()
		s.closeRecordPage(rec.ID)
		rootCtx := s.rootCtx
		if rootCtx == nil {
			rootCtx = context.Background()
		}
		for {
			if err := s.markWorkerHardTimeout(*rec, time.Now()); err == nil {
				break
			}
			select {
			case <-rootCtx.Done():
				return fmt.Errorf("%w: 验收 worker 硬超时且安全终态尚未持久化", platform.ErrUnknown)
			case <-time.After(5 * time.Second):
			}
		}
		var current publish.Record
		if err := s.db.Select("status, attempt_id").First(&current, rec.ID).Error; err == nil &&
			current.AttemptID == rec.AttemptID && current.Status == publish.StatusSuccess {
			s.clearWorkerAbandoned(rec.ID, rec.AttemptID)
			return nil
		}
		return fmt.Errorf("%w: 验收 worker 硬超时，发布失败且账号已锁定", platform.ErrUnknown)
	}
}

func (s *Service) resumeAcceptanceBeforeSubmit(in AcceptancePublishInput, spec Spec, rec *publish.Record) (*publish.Record, error) {
	if !canResumeAcceptanceBeforeSubmit(rec) {
		return nil, ErrAcceptanceLocked
	}
	acc, err := s.accounts.GetForPublish(in.TenantID, in.AccountID)
	if err != nil {
		return nil, ErrNotFound
	}
	resumeErr := s.db.Transaction(func(tx *gorm.DB) error {
		var lockedID int64
		if err := tx.Table("platform_accounts").Clauses(clause.Locking{Strength: "UPDATE"}).
			Select("id").Where("id = ? AND tenant_id = ?", in.AccountID, acc.TenantID).
			Scan(&lockedID).Error; err != nil {
			return err
		}
		if lockedID == 0 {
			return ErrNotFound
		}
		if err := expireStaleAccountBrowserLeasesTx(tx, in.AccountID, time.Now()); err != nil {
			return err
		}
		var browserBusy int64
		if err := tx.Model(&LoginSession{}).
			Where("target_account_id = ? AND status = ? AND phase IN ?", in.AccountID, LoginStatusWaiting,
				[]string{LoginPhaseManualBrowse, LoginPhaseManualSaving}).Count(&browserBusy).Error; err != nil {
			return err
		}
		if browserBusy > 0 {
			return ErrAccountPublishing
		}
		var desktopBusy int64
		if err := tx.Table("desktop_login_sessions").
			Where("target_account_id = ? AND mode IN ? AND status IN ?", in.AccountID,
				[]string{"relogin", "open"}, []string{"waiting_credentials", "uploaded", "validating", "confirmation_required"}).
			Count(&desktopBusy).Error; err != nil {
			return err
		}
		if desktopBusy > 0 {
			return ErrAccountPublishing
		}
		var publishBusy int64
		if err := tx.Model(&publish.Record{}).
			Where("account_id = ? AND id <> ? AND status IN ?", in.AccountID, rec.ID,
				[]string{publish.StatusPending, publish.StatusRunning}).Count(&publishBusy).Error; err != nil {
			return err
		}
		if publishBusy > 0 {
			return ErrAccountPublishing
		}
		var attempt acceptancePublishAttempt
		if err := tx.Where("tenant_id = ? AND platform_code = ? AND account_id = ? AND article_id = ? AND record_id = ?",
			in.TenantID, spec.Code, in.AccountID, in.ArticleID, rec.ID).First(&attempt).Error; err != nil {
			return ErrAcceptanceLocked
		}
		var current publish.Record
		if err := tx.Where("id = ? AND tenant_id = ?", rec.ID, in.TenantID).First(&current).Error; err != nil {
			return err
		}
		if !canResumeAcceptanceBeforeSubmit(&current) {
			return ErrAcceptanceLocked
		}
		var ex recordExtra
		_ = json.Unmarshal(current.Extra, &ex)
		ex.CurrentStep = "重新验证后真实验收"
		ex.StepHistory = append(ex.StepHistory, ex.CurrentStep)
		extraJSON, _ := json.Marshal(ex)
		res := tx.Model(&publish.Record{}).
			Where("id = ? AND tenant_id = ? AND status = ? AND error_code = ?", current.ID, in.TenantID, publish.StatusFailed, current.ErrorCode).
			Updates(map[string]any{
				"status": publish.StatusRunning, "error_code": "", "error_message": "",
				"executor_revision":    s.onlineExecutorRevision(),
				"declare_ai_generated": acceptanceDeclareAIGenerated(spec.Code, current.DeclareAIGenerated),
				"extra":                extraJSON, "updated_at": time.Now(),
			})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return ErrAcceptanceLocked
		}
		if err := tx.Model(&acceptancePublishAttempt{}).Where("id = ?", attempt.ID).
			Updates(map[string]any{"status": publish.StatusRunning, "updated_at": time.Now()}).Error; err != nil {
			return err
		}
		current.Status = publish.StatusRunning
		current.ErrorCode = ""
		current.ErrorMessage = ""
		current.DeclareAIGenerated = acceptanceDeclareAIGenerated(spec.Code, current.DeclareAIGenerated)
		current.Extra = extraJSON
		*rec = current
		return nil
	})
	return rec, resumeErr
}

func canResumeAcceptanceBeforeSubmit(rec *publish.Record) bool {
	if rec == nil || rec.Status != publish.StatusFailed {
		return false
	}
	// Durable submit evidence always wins over legacy step text. Older
	// acceptance records did not consistently append the final step before a
	// crash, but the checkpoint/receipt still proves that retrying could create
	// a duplicate third-party post.
	if RecordHasFinalSubmitEvidence(*rec) {
		return false
	}
	var ex recordExtra
	if json.Unmarshal(rec.Extra, &ex) != nil || !ex.Acceptance {
		return false
	}
	for _, step := range ex.StepHistory {
		if isAcceptanceFinalSubmitStep(step) {
			return false
		}
	}
	if rec.ErrorCode == "captcha" {
		return true
	}
	// Acceptance runs obey the same durable pre-submit contract as ordinary
	// online records. A publisher repair must resume this exact record (and its
	// unique acceptance attempt), never create a replacement or fail over to a
	// different account. Legacy rows without retry_safety remain fail-closed.
	if retryablePreSubmitFailure(*rec) {
		return true
	}
	// 一点号当前确认弹窗出现前不会发出保存/发布请求。同步“确认提交”检查点不存在
	// 时，仅明确发生在提交前的 platform_down 允许用户再次确认后恢复同一 record；旧版“提交一点
	// 号审核”检查点同样记录在首次底部按钮点击前。
	if rec.PlatformCode == "yidian" && rec.ErrorCode == "platform_down" {
		for _, step := range ex.StepHistory {
			if strings.Contains(step, "打开一点号发布确认") || step == "提交一点号审核" {
				return true
			}
		}
	}
	return false
}

func isAcceptanceFinalSubmitStep(step string) bool {
	return strings.Contains(step, "提交列举网分类信息") || strings.Contains(step, "确认提交一点号审核")
}

func (s *Service) acceptanceAttemptResult(tenantID int64, spec Spec, accountID, articleID int64) (*AcceptancePublishResult, error) {
	var attempt acceptancePublishAttempt
	if err := s.db.Where("tenant_id = ? AND platform_code = ? AND account_id = ? AND article_id = ?",
		tenantID, spec.Code, accountID, articleID).First(&attempt).Error; err != nil {
		return nil, err
	}
	var rec publish.Record
	if err := s.db.Where("id = ? AND tenant_id = ?", attempt.RecordID, tenantID).First(&rec).Error; err != nil {
		return &AcceptancePublishResult{
			RecordID: attempt.RecordID, PlatformCode: spec.Code, PlatformName: spec.Name,
			AccountID: accountID, ArticleID: articleID, Status: attempt.Status,
		}, nil
	}
	return acceptanceResultFromRecord(spec, &rec), nil
}

func acceptanceResultFromRecord(spec Spec, rec *publish.Record) *AcceptancePublishResult {
	var ex recordExtra
	_ = json.Unmarshal(rec.Extra, &ex)
	return &AcceptancePublishResult{
		RecordID: rec.ID, PlatformCode: spec.Code, PlatformName: spec.Name,
		AccountID: rec.AccountID, ArticleID: rec.ArticleID, Status: rec.Status,
		PlatformPostID: rec.PlatformPostID, PublishedURL: rec.PublishedURL,
		PreviewURL: ex.PreviewURL, ErrorCode: rec.ErrorCode, ErrorMessage: rec.ErrorMessage,
	}
}

// safeAcceptanceError 是真站验收的门户/数据库脱敏边界：保留 errors.Is 分类，但不保留
// 执行器原始 URL、响应体、表单值或异常 detail。详细现场只允许进入受控调试包。
func safeAcceptanceError(spec Spec, err error) error {
	name := strings.TrimSpace(spec.Name)
	if name == "" {
		name = strings.TrimSpace(spec.Code)
	}
	if name == "" {
		name = "平台"
	}
	switch {
	case isTransportAmbiguousPlatformError(err):
		return &transportAmbiguousPlatformError{err: fmt.Errorf("%w: %s发布响应中断，禁止自动重试", platform.ErrUnknown, name)}
	case errors.Is(err, platform.ErrLoginRequired):
		return fmt.Errorf("%w: %s登录态失效", platform.ErrLoginRequired, name)
	case errors.Is(err, platform.ErrCaptcha):
		return fmt.Errorf("%w: %s验证码未通过", platform.ErrCaptcha, name)
	case errors.Is(err, platform.ErrRateLimit):
		return fmt.Errorf("%w: %s限制发布频率", platform.ErrRateLimit, name)
	case errors.Is(err, platform.ErrContentRejected):
		return fmt.Errorf("%w: %s拒绝本次内容", platform.ErrContentRejected, name)
	case errors.Is(err, platform.ErrAccountBanned):
		return fmt.Errorf("%w: %s账号不可用", platform.ErrAccountBanned, name)
	case errors.Is(err, platform.ErrPlatformDown):
		return fmt.Errorf("%w: %s当前不可用", platform.ErrPlatformDown, name)
	case errors.Is(err, platform.ErrUnsupported):
		return fmt.Errorf("%w: %s发布器不支持本次操作", platform.ErrUnsupported, name)
	default:
		return fmt.Errorf("%w: %s发布失败，禁止自动重试", platform.ErrUnknown, name)
	}
}
