package metric

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/go-rod/rod"
	"go.uber.org/zap"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/yuanxujie/geo-system/internal/domain/metric/prober"
	"github.com/yuanxujie/geo-system/internal/domain/metric/rule"
	"github.com/yuanxujie/geo-system/internal/domain/platform"
	"github.com/yuanxujie/geo-system/internal/domain/platform/browserkit"
	"github.com/yuanxujie/geo-system/internal/domain/platformaccount"
	infraBrowser "github.com/yuanxujie/geo-system/internal/infra/browser"
)

const (
	metricManualBrowserSessionTTL  = 30 * time.Minute
	manualWorkerDrainTimeout       = 15 * time.Second
	manualSessionStaleAfter        = 30 * time.Second
	manualSessionReconcileInterval = 30 * time.Second
	manualDirectCloseNote          = "正在直接关闭,本次登录态不会保存"
)

var (
	ErrManualSessionConflict  = errors.New("该账号已在另一个登录或平台窗口中使用")
	ErrAccountHasActiveTask   = errors.New("该账号有执行中或待核对的测评询问,请稍后再打开平台")
	ErrAccountManualBrowsing  = errors.New("该账号正在手动操作平台,请关闭平台窗口后重试")
	ErrManualSessionBusy      = errors.New("正在保存或关闭手动会话,请稍候")
	ErrManualSessionExpiring  = errors.New("会话即将超时,请重新打开平台后再保存")
	ErrManualBrowserNotReady  = errors.New("平台页面正在准备中,请稍候")
	ErrManualCredentialReject = errors.New("登录态校验失败")
)

func manualBrowserPhases() []string {
	return []string{LoginPhaseManualBrowse, LoginPhaseManualSaving}
}

func metricManualSessionCredentialScope(sessionID int64) string {
	return fmt.Sprintf("manual-session:%d", sessionID)
}

func metricManualCandidateCredentialScope(sessionID int64) string {
	return fmt.Sprintf("manual-candidate:%d", sessionID)
}

func metricManualCookieRestoreFailureNote(_ error) string {
	return "还原账号 Cookie 失败"
}

func safeBrowserErrorType(err error) string {
	if err == nil {
		return ""
	}
	return fmt.Sprintf("%T", err)
}

func isManualBrowserPhase(phase string) bool {
	return phase == LoginPhaseManualBrowse || phase == LoginPhaseManualSaving
}

func isMetricUniqueConstraintError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "duplicate entry") || strings.Contains(msg, "unique constraint") ||
		strings.Contains(msg, "duplicate key")
}

// CreateManualBrowserSession opens a tenant account. A running query or an
// unreleased dispatch lease still owns it; pending queries wait once a manual
// session has been created.
func (s *Service) CreateManualBrowserSession(ctx context.Context, tenantID, userID, accountID int64) (*LoginSession, error) {
	return s.createManualBrowserSession(ctx, tenantID, userID, accountID, false)
}

// CreateOperatorPriorityBrowserSession is exposed only by the platform-admin
// route. Its account-row lock orders the new session against query claims; an
// existing dispatched query may continue in its own browser context.
func (s *Service) CreateOperatorPriorityBrowserSession(ctx context.Context, tenantID, userID, accountID int64) (*LoginSession, error) {
	return s.createManualBrowserSession(ctx, tenantID, userID, accountID, true)
}

func (s *Service) createManualBrowserSession(ctx context.Context, tenantID, userID, accountID int64, operatorPriority bool) (*LoginSession, error) {
	if err := s.ensureMetricAccountWritable(tenantID); err != nil {
		return nil, err
	}
	if err := s.ensureMetricUsable(tenantID); err != nil {
		return nil, err
	}
	if s.accountsSvc == nil || s.rules == nil || s.browser == nil || !s.browser.Available() {
		return nil, errors.New("浏览器环境未就绪,请稍后重试")
	}
	// Manual metric browsing is private-account-only. Never use the publish
	// union scope here: guessing a public-pool ID must remain indistinguishable
	// from a missing account.
	acc, bundle, err := s.accountsSvc.GetWithCookies(tenantID, accountID)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	ruleRow, err := s.rules.GetByCode(ctx, acc.PlatformCode)
	if err != nil || ruleRow == nil || ruleRow.Enabled == 0 {
		return nil, errors.New("该 AI 平台规则不存在或已停用")
	}

	proxyID, proxyURL, err := s.resolveCredentialExecutionRoute(acc)
	if err != nil {
		return nil, err
	}

	now := time.Now()
	sess := &LoginSession{
		TenantID:                  tenantID,
		PlatformCode:              acc.PlatformCode,
		AccountID:                 accountID,
		TargetAccountID:           accountID,
		ExpectedCredentialVersion: acc.CredentialVersion,
		Status:                    LoginStatusWaiting,
		Phase:                     LoginPhaseManualBrowse,
		ProxyID:                   proxyID,
		ExpiresAt:                 now.Add(metricManualBrowserSessionTTL),
		CreatedBy:                 userID,
		WorkerID:                  newWorkerID(),
	}
	err = s.repo.DB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// Query claims hold this gate before counting proxy capacity. Lock it
		// first so a newly created manual window cannot be missed by a claim
		// on another account sharing the same proxy.
		var gate struct{ ID int64 }
		if err := tx.Table("metric_query_dispatch_gate").Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = 1").Take(&gate).Error; err != nil {
			return err
		}
		if err := s.LockMetricAccountWritable(tx, tenantID); err != nil {
			return err
		}
		if err := lockMetricAccountRows(tx, tenantID, []int64{accountID}); err != nil {
			return err
		}
		var current struct{ CredentialVersion uint64 }
		if err := tx.Table("platform_accounts").Select("credential_version").Where("id = ?", accountID).Take(&current).Error; err != nil {
			return err
		}
		if current.CredentialVersion != acc.CredentialVersion {
			return ErrAccountCredentialChanged
		}
		if err := verifyLockedAccountRouteUnchanged(tx, tenantID, accountID, acc.PlatformCode, sess.ProxyID); err != nil {
			return err
		}
		var desktopActive int64
		if err := tx.Table("desktop_login_sessions").
			Where("target_account_id = ? AND mode IN ? AND status IN ?", accountID,
				[]string{"relogin", "open"}, []string{"waiting_credentials", "uploaded", "validating", "confirmation_required"}).
			Count(&desktopActive).Error; err != nil {
			return err
		}
		if desktopActive > 0 {
			return ErrManualSessionConflict
		}
		// Query state and dispatch ownership, not the parent task status,
		// determine whether this account is genuinely occupied.
		count, err := metricManualAccountQueryOccupancy(tx, accountID)
		if err != nil {
			return err
		}
		if !operatorPriority && count > 0 {
			return ErrAccountHasActiveTask
		}
		if operatorPriority {
			sess.ActiveQueryCount = count
		}
		return tx.Create(sess).Error
	})
	if err != nil {
		if isMetricUniqueConstraintError(err) {
			return nil, ErrManualSessionConflict
		}
		return nil, err
	}

	bgCtx, cancel := context.WithDeadline(s.rootCtx, sess.ExpiresAt)
	var once sync.Once
	safeCancel := func() { once.Do(cancel) }
	s.registerLoginRuntime(sess.ID, bgCtx, safeCancel)
	s.manualDoneMu.Lock()
	s.manualDone[sess.ID] = make(chan struct{})
	s.manualDoneMu.Unlock()
	go s.runManualBrowserWorker(bgCtx, safeCancel, *sess, *acc, *bundle, ruleRow, proxyURL)
	s.attachLoginNetworkRoute(sess)
	return sess, nil
}

// metricManualAccountQueryOccupancy includes unreleased terminal leases: their
// browser may still be active even though the query result is final.
func metricManualAccountQueryOccupancy(tx *gorm.DB, accountID int64) (int64, error) {
	var count int64
	query := tx.Model(&Query{}).
		Where("account_id = ? AND (status = ? OR dispatch_owner <> '')", accountID, QueryStatusRunning)
	err := query.Count(&count).Error
	return count, err
}

// staleMetricManualSessions only audits stale manual sessions. Age alone never
// proves a browser worker, viewer or account context has stopped, so neither
// startup nor periodic scans may release the account.
func staleMetricManualSessions(db *gorm.DB, accountID int64, now time.Time) ([]LoginSession, error) {
	var rows []LoginSession
	if db == nil {
		return rows, nil
	}
	query := db.Model(&LoginSession{}).
		Select("id", "tenant_id", "target_account_id", "created_by", "phase", "worker_id", "expires_at", "updated_at").
		Where("status IN ? AND phase IN ? AND ((phase = ? AND updated_at <= ?) OR expires_at <= ?)",
			[]string{LoginStatusWaiting, LoginStatusScanned}, manualBrowserPhases(),
			LoginPhaseManualSaving, now.Add(-manualSessionStaleAfter), now)
	if accountID > 0 {
		query = query.Where("target_account_id = ?", accountID)
	}
	err := query.Order("id").Find(&rows).Error
	return rows, err
}

func (s *Service) auditStaleMetricManualSessions(now time.Time) {
	rows, err := staleMetricManualSessions(s.repo.DB().WithContext(s.rootCtx), 0, now)
	if err != nil {
		s.log.Warn("metric scan stale manual sessions failed", zap.Error(err))
		return
	}
	for _, row := range rows {
		if s.metricManualWorkerCleanupComplete(row.ID) {
			if err := s.finalizeMetricManualSessionAfterCleanup(row.ID, ""); err == nil {
				s.scheduleMetricManualWorkerForget(row.ID)
				continue
			} else {
				s.log.Error("metric manual session cleanup complete but terminal persistence failed",
					zap.Int64("session", row.ID), zap.Int64("account", row.TargetAccountID),
					zap.String("worker", row.WorkerID), zap.Error(err))
				continue
			}
		}
		// In particular, a different server instance cannot infer that the
		// old worker is dead from its missing local runtime entry.
		s.log.Error("metric manual session retained; worker cleanup unproven",
			zap.Int64("session", row.ID), zap.Int64("account", row.TargetAccountID),
			zap.String("worker", row.WorkerID), zap.String("phase", row.Phase))
	}
}

func (s *Service) manualSessionReconcileLoop() {
	s.auditStaleMetricManualSessions(time.Now())
	ticker := time.NewTicker(manualSessionReconcileInterval)
	defer ticker.Stop()
	for {
		select {
		case <-s.rootCtx.Done():
			return
		case now := <-ticker.C:
			s.auditStaleMetricManualSessions(now)
		}
	}
}

func (s *Service) runManualBrowserWorker(
	ctx context.Context,
	cancel context.CancelFunc,
	sess LoginSession,
	acc platformaccount.Account,
	original platform.CookieBundle,
	ruleRow *rule.Rule,
	proxyURL string,
) {
	cleanupConfirmed := true
	terminalNote := ""
	// Registered first so all viewer, page and scoped-context cleanup defers
	// finish before a terminal DB state can release this account.
	defer func() {
		cancel()
		s.unregisterLoginRuntime(sess.ID)
		terminalPersisted := false
		if cleanupConfirmed {
			if err := s.finalizeMetricManualSessionAfterCleanup(sess.ID, terminalNote); err != nil {
				s.log.Error("metric manual worker cleanup complete but terminal persistence failed",
					zap.Int64("session", sess.ID), zap.Int64("account", sess.TargetAccountID), zap.Error(err))
			} else {
				terminalPersisted = true
			}
		} else {
			s.log.Error("metric manual session retained; local cleanup not confirmed",
				zap.Int64("session", sess.ID), zap.Int64("account", sess.TargetAccountID))
		}
		s.finishMetricManualWorker(sess.ID, cleanupConfirmed, terminalPersisted)
	}()
	defer func() {
		if r := recover(); r != nil {
			cleanupConfirmed = false
			s.log.Error("metric manual browser worker panic", zap.Int64("session", sess.ID), zap.Any("panic", r))
		}
	}()

	credentialScope := metricManualSessionCredentialScope(sess.ID)
	isolated, err := prober.AcquireMetricCredentialContext(s.browser, acc.ID, proxyURL, original, credentialScope)
	if err != nil {
		terminalNote = "创建账号浏览器失败"
		return
	}
	// Register context cleanup before NewPage: target creation itself can fail
	// after the unique manual scope has already entered Manager's reuse map.
	defer func() {
		if discardErr := prober.DiscardMetricCredentialContext(s.browser, acc.ID, proxyURL, original, credentialScope); discardErr != nil {
			cleanupConfirmed = false
			s.log.Warn("metric discard manual session context failed",
				zap.Int64("session", sess.ID), zap.Int64("account", acc.ID), zap.Int64("proxy", sess.ProxyID),
				zap.String("error_type", safeBrowserErrorType(discardErr)))
		}
	}()
	page, err := isolated.NewPage()
	if err != nil {
		terminalNote = "打开平台页面失败"
		return
	}
	defer func() {
		cancel()
		if !s.waitSessionViewers(sess.ID, manualViewerDrainTimeout) {
			cleanupConfirmed = false
			s.log.Warn("metric manual viewers did not drain before cleanup",
				zap.Int64("session", sess.ID), zap.Int64("account", acc.ID), zap.Int64("proxy", sess.ProxyID))
		}
		if closeErr := infraBrowser.ClosePageBounded(page, 5*time.Second); closeErr != nil {
			cleanupConfirmed = false
			s.log.Warn("metric manual page close failed",
				zap.Int64("session", sess.ID), zap.Int64("account", acc.ID), zap.Int64("proxy", sess.ProxyID),
				zap.String("error_type", safeBrowserErrorType(closeErr)))
		}
	}()
	platform.CapLoginViewport(page)
	_ = prober.InjectStealth(page)
	prober.EnableFocusEmulation(page)
	prober.ApplyChineseDesktopUA(page)

	s.sessionPagesMu.Lock()
	s.sessionPages[sess.ID] = page
	s.sessionPagesMu.Unlock()
	defer func() {
		s.sessionPagesMu.Lock()
		delete(s.sessionPages, sess.ID)
		s.sessionPagesMu.Unlock()
	}()

	p := page.Context(ctx)
	if err := browserkit.ApplyCookies(p.Timeout(8*time.Second), original); err != nil {
		s.log.Warn("metric manual cookie restore failed",
			zap.Int64("session", sess.ID), zap.String("error_type", safeBrowserErrorType(err)))
		terminalNote = metricManualCookieRestoreFailureNote(err)
		return
	}
	targetURL := metricRuleHomeURL(ruleRow)
	var removeStorageInjection func() error
	if parsed, parseErr := url.Parse(targetURL); parseErr == nil && parsed.Scheme != "" && parsed.Host != "" {
		origin := parsed.Scheme + "://" + parsed.Host
		removeStorageInjection, err = browserkit.InjectStorageOnNewDocument(p.Timeout(8*time.Second), origin, original)
		if err != nil {
			s.log.Warn("metric manual browser storage injection setup failed",
				zap.Int64("session", sess.ID), zap.String("stage", "install"),
				zap.String("error_type", safeBrowserErrorType(err)))
		}
	}
	if err := rod.Try(func() { p.Timeout(20 * time.Second).MustNavigate(targetURL) }); err != nil {
		// 页面已经交给 viewer。重站导航超时不提前结束,用户仍可看到加载进度并继续操作。
		s.log.Warn("metric manual browser navigate slow or failed",
			zap.Int64("session", sess.ID), zap.String("platform", acc.PlatformCode),
			zap.String("error_type", safeBrowserErrorType(err)))
	}
	if removeStorageInjection != nil {
		if err := removeStorageInjection(); err != nil {
			s.log.Warn("metric remove initial storage injection failed",
				zap.Int64("session", sess.ID), zap.String("stage", "remove"),
				zap.String("error_type", safeBrowserErrorType(err)))
		}
	}

	<-ctx.Done()
	if s.metricLoginStatus(sess.ID) != LoginStatusWaiting {
		return
	}
	if !time.Now().Before(sess.ExpiresAt) {
		terminalNote = "手动操作已超时,本次登录态未保存"
		return
	}
	if s.metricManualPhase(sess.ID) == LoginPhaseManualBrowse {
		terminalNote = "服务重启导致手动操作中断,本次登录态未保存"
	}
}

func metricRuleHomeURL(ruleRow *rule.Rule) string {
	if ruleRow == nil {
		return "about:blank"
	}
	if home := strings.TrimSpace(ruleRow.HomeURL); home != "" {
		return home
	}
	if login := strings.TrimSpace(ruleRow.LoginURL); login != "" {
		return login
	}
	return "about:blank"
}

// GetManualBrowserSession 单查手动浏览会话,保持 tenant、创建人和会话用途三重隔离。
func (s *Service) GetManualBrowserSession(ctx context.Context, tenantID, userID, id int64) (*LoginSession, error) {
	if err := s.ensureMetricAccountWritable(tenantID); err != nil {
		return nil, err
	}
	sess, err := s.getLoginSessionForActor(ctx, tenantID, userID, id)
	if err != nil {
		return nil, err
	}
	if !isManualBrowserPhase(sess.Phase) {
		return nil, ErrNotFound
	}
	s.attachLoginNetworkRoute(sess)
	return sess, nil
}

// SaveManualBrowserSession 收集当前完整登录态并用平台 health_check 做 fail-closed 校验。
// 校验失败时恢复到 manual_browse,页面与数据库原凭据都保留。
func (s *Service) SaveManualBrowserSession(ctx context.Context, tenantID, userID, id int64) (*LoginSession, error) {
	// This is also the final credential commit boundary. Re-check the live
	// organization setting so a mid-session switch to platform management wins.
	if err := s.ensureMetricAccountWritable(tenantID); err != nil {
		return nil, err
	}
	sess, err := s.GetManualBrowserSession(ctx, tenantID, userID, id)
	if err != nil {
		return nil, err
	}
	if sess.Status != LoginStatusWaiting {
		return nil, ErrNotFound
	}
	if !s.metricManualWorkerOwned(id) {
		return nil, ErrManualSessionBusy
	}
	if time.Until(sess.ExpiresAt) <= 45*time.Second {
		return nil, ErrManualSessionExpiring
	}
	db := s.repo.DB()
	res := db.Model(&LoginSession{}).
		Where("id = ? AND tenant_id = ? AND created_by = ? AND status = ? AND phase = ?",
			id, tenantID, userID, LoginStatusWaiting, LoginPhaseManualBrowse).
		Updates(map[string]any{"phase": LoginPhaseManualSaving, "updated_at": time.Now()})
	if res.Error != nil {
		return nil, res.Error
	}
	if res.RowsAffected == 0 {
		return nil, ErrManualSessionBusy
	}
	restoreBrowse := func() {
		result := db.Model(&LoginSession{}).
			Where("id = ? AND tenant_id = ? AND created_by = ? AND status = ? AND phase = ? AND manual_confirm = 0",
				id, tenantID, userID, LoginStatusWaiting, LoginPhaseManualSaving).
			Updates(map[string]any{"phase": LoginPhaseManualBrowse, "updated_at": time.Now()})
		if result.Error == nil && result.RowsAffected > 0 && !s.resumeSessionViewers(id) {
			s.log.Warn("metric manual viewer session could not resume after validation failure",
				zap.Int64("session", id), zap.Int64("tenant", tenantID), zap.Int64("account", sess.TargetAccountID))
		}
	}
	if !s.pauseSessionViewers(id, manualViewerDrainTimeout) {
		s.log.Warn("metric manual viewers did not stop before credential validation",
			zap.Int64("session", id), zap.Int64("tenant", tenantID), zap.Int64("account", sess.TargetAccountID), zap.Int64("proxy", sess.ProxyID))
		restoreBrowse()
		return nil, ErrManualSessionBusy
	}

	page := s.GetSessionPage(id)
	if page == nil {
		restoreBrowse()
		return nil, ErrManualBrowserNotReady
	}
	ruleRow, err := s.rules.GetByCode(ctx, sess.PlatformCode)
	if err != nil {
		restoreBrowse()
		return nil, fmt.Errorf("读取平台规则失败: %w", err)
	}
	if ruleRow == nil || ruleRow.Enabled == 0 {
		restoreBrowse()
		return nil, errors.New("平台规则不存在或已停用")
	}
	targetURL := metricRuleHomeURL(ruleRow)
	saveCtx, cancel := context.WithTimeout(s.rootCtx, 45*time.Second)
	defer cancel()
	p := page.Context(saveCtx)
	if err := rod.Try(func() { p.Timeout(20 * time.Second).MustNavigate(targetURL) }); err != nil {
		restoreBrowse()
		return nil, fmt.Errorf("返回平台主页失败,请稍后重试: %w", err)
	}
	bundle, err := prober.CollectCookies(p.Timeout(12 * time.Second))
	if err != nil || len(bundle.Cookies) == 0 {
		restoreBrowse()
		if err == nil {
			err = errors.New("未检测到 Cookie")
		}
		return nil, fmt.Errorf("%w: 收集登录态失败: %v", ErrManualCredentialReject, err)
	}
	proxyURL := s.metricSessionProxyURL(saveCtx, sess)
	if loginSessionLostAssignedProxy(sess, proxyURL) {
		restoreBrowse()
		return nil, ErrProxyUnavailable
	}
	metricProber := prober.NewRuleProber(ruleRow)
	candidateScope := metricManualCandidateCredentialScope(id)
	report, err := metricProber.CheckHealthInCredentialScope(saveCtx, s.browser, &platform.Account{
		ID:           sess.TargetAccountID,
		TenantID:     tenantID,
		PlatformCode: sess.PlatformCode,
		Cookies:      bundle,
	}, proxyURL, candidateScope)
	if discardErr := prober.DiscardMetricCredentialContext(s.browser, sess.TargetAccountID, proxyURL, bundle, candidateScope); discardErr != nil {
		s.log.Warn("metric discard manual candidate context failed",
			zap.Int64("session", id), zap.Int64("tenant", tenantID), zap.Int64("account", sess.TargetAccountID),
			zap.String("error_type", safeBrowserErrorType(discardErr)))
	}
	if err != nil || report.Status != platformaccount.StatusHealthy || !report.OK {
		restoreBrowse()
		detail := report.Note
		if err != nil {
			detail = err.Error()
		}
		if strings.TrimSpace(detail) == "" {
			detail = "平台健康规则未判定为已登录"
		}
		return nil, fmt.Errorf("%w: %s", ErrManualCredentialReject, detail)
	}

	now := time.Now()
	err = db.Transaction(func(tx *gorm.DB) error {
		if err := s.LockMetricAccountWritable(tx, tenantID); err != nil {
			return err
		}
		if _, err := s.accountsSvc.CommitCredentialCandidateInTx(tx, platformaccount.CommitCredentialCandidateInput{
			TenantID: tenantID, AccountID: sess.TargetAccountID, PlatformCode: sess.PlatformCode,
			ExpectedVersion: sess.ExpectedCredentialVersion, Bundle: bundle,
			Status: platformaccount.StatusHealthy, Note: "手动操作已保存登录态", AllowUnverifiedSubject: true,
		}); err != nil {
			return fmt.Errorf("保存账号登录态失败: %w", err)
		}
		result := tx.Model(&LoginSession{}).
			Where("id = ? AND tenant_id = ? AND created_by = ? AND status = ? AND phase = ?",
				id, tenantID, userID, LoginStatusWaiting, LoginPhaseManualSaving).
			Updates(map[string]any{
				"manual_confirm": 1,
				"note":           "登录态已保存,正在关闭浏览器",
				"updated_at":     now,
			})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			return ErrManualSessionBusy
		}
		return nil
	})
	if err != nil {
		restoreBrowse()
		return nil, err
	}
	s.cancelMetricSessionWorker(id)
	if !s.waitMetricManualWorker(id, manualWorkerDrainTimeout) {
		s.log.Warn("metric manual worker cleanup exceeded deadline after credentials committed; account retained",
			zap.Int64("session", id), zap.Int64("tenant", tenantID), zap.Int64("account", sess.TargetAccountID), zap.Int64("proxy", sess.ProxyID))
		return nil, ErrManualSessionBusy
	}
	// The owning worker persists success only after its viewer, page and
	// credential-scoped context have all stopped. A different instance may
	// never infer cleanup from a missing local done channel.
	current, err := s.GetManualBrowserSession(context.Background(), tenantID, userID, id)
	if err != nil {
		return nil, err
	}
	if current.Status != LoginStatusSuccess || current.ManualConfirm != 1 {
		return nil, ErrManualSessionBusy
	}
	return current, nil
}

// CloseManualBrowserSession 丢弃登录态变化并释放浏览器。保存阶段不能被另一请求打断。
func (s *Service) CloseManualBrowserSession(ctx context.Context, tenantID, userID, id int64) error {
	return s.closeManualBrowserSession(ctx, tenantID, userID, id, manualWorkerDrainTimeout)
}

func (s *Service) closeManualBrowserSession(ctx context.Context, tenantID, userID, id int64, drainTimeout time.Duration) error {
	sess, err := s.GetManualBrowserSession(ctx, tenantID, userID, id)
	if err != nil {
		return err
	}
	if sess.Status == LoginStatusWaiting {
		if !s.metricManualWorkerOwned(id) {
			return ErrManualSessionBusy
		}
		res := s.repo.DB().Model(&LoginSession{}).
			Where("id = ? AND tenant_id = ? AND created_by = ? AND status = ? AND phase = ?",
				id, tenantID, userID, LoginStatusWaiting, LoginPhaseManualBrowse).
			Updates(map[string]any{
				"phase":      LoginPhaseManualSaving,
				"note":       manualDirectCloseNote,
				"updated_at": time.Now(),
			})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return ErrManualSessionBusy
		}
		s.cancelMetricSessionWorker(id)
		if !s.waitMetricManualWorker(id, drainTimeout) {
			s.log.Warn("metric manual worker cleanup exceeded deadline while closing; account retained",
				zap.Int64("session", id), zap.Int64("tenant", tenantID), zap.Int64("account", sess.TargetAccountID), zap.Int64("proxy", sess.ProxyID))
			return ErrManualSessionBusy
		}
		current, err := s.GetManualBrowserSession(context.Background(), tenantID, userID, id)
		if err != nil {
			return err
		}
		if current.Status != LoginStatusCancelled {
			return ErrManualSessionBusy
		}
		return nil
	}
	if sess.Status == LoginStatusScanned {
		return ErrManualSessionBusy
	}
	return nil
}

func (s *Service) activeManualAccountIDs(tenantID int64, platformCode string) map[int64]bool {
	out := map[int64]bool{}
	if s.repo == nil || tenantID <= 0 {
		return out
	}
	q := s.repo.DB().Model(&LoginSession{}).
		Where("tenant_id = ? AND target_account_id > 0 AND status IN ? AND phase IN ?",
			tenantID, []string{LoginStatusWaiting, LoginStatusScanned}, manualBrowserPhases())
	if platformCode != "" {
		q = q.Where("platform_code = ?", platformCode)
	}
	var ids []int64
	if err := q.Pluck("target_account_id", &ids).Error; err != nil {
		return out
	}
	for _, id := range ids {
		out[id] = true
	}
	return out
}

// ActiveManualBrowserSession returns the genuine active window occupying an
// account, for a structured 409 response. It never exposes credentials.
func (s *Service) ActiveManualBrowserSession(ctx context.Context, tenantID, accountID int64) *LoginSession {
	var sess LoginSession
	err := s.repo.DB().WithContext(ctx).
		Where("tenant_id = ? AND target_account_id = ? AND status IN ? AND phase IN ?",
			tenantID, accountID, []string{LoginStatusWaiting, LoginStatusScanned}, manualBrowserPhases()).
		Order("id DESC").First(&sess).Error
	if err != nil {
		return nil
	}
	return &sess
}

func (s *Service) accountManualBrowserActive(tenantID, accountID int64) bool {
	if accountID <= 0 {
		return false
	}
	return s.activeManualAccountIDs(tenantID, "")[accountID]
}

func (s *Service) metricSessionProxyURL(ctx context.Context, sess *LoginSession) string {
	return s.resolveLoginSessionProxyURL(ctx, sess)
}

func (s *Service) cancelMetricSessionWorker(id int64) {
	s.cancelLoginRuntime(id)
}

func (s *Service) metricManualWorkerOwned(id int64) bool {
	s.manualDoneMu.Lock()
	_, owned := s.manualDone[id]
	s.manualDoneMu.Unlock()
	return owned
}

func (s *Service) metricManualWorkerCleanupComplete(id int64) bool {
	s.manualDoneMu.Lock()
	done := s.manualDone[id]
	s.manualDoneMu.Unlock()
	if done == nil {
		return false
	}
	select {
	case <-done:
		return true
	default:
		return false
	}
}

func (s *Service) finishMetricManualWorker(id int64, cleanupConfirmed, terminalPersisted bool) {
	s.manualDoneMu.Lock()
	done := s.manualDone[id]
	if cleanupConfirmed && done != nil {
		close(done)
	}
	s.manualDoneMu.Unlock()
	if cleanupConfirmed && terminalPersisted {
		s.scheduleMetricManualWorkerForget(id)
	}
}

func (s *Service) scheduleMetricManualWorkerForget(id int64) {
	// Keep the closed signal briefly so a concurrent save/close request can
	// observe cleanup; a later terminal session needs no in-memory lease.
	time.AfterFunc(time.Minute, func() {
		s.manualDoneMu.Lock()
		delete(s.manualDone, id)
		s.manualDoneMu.Unlock()
	})
}

func (s *Service) waitMetricManualWorker(id int64, timeout time.Duration) bool {
	s.manualDoneMu.Lock()
	done := s.manualDone[id]
	s.manualDoneMu.Unlock()
	// Missing means this instance never owned the browser. It is not proof
	// that a remote worker, viewer or Chromium context has stopped.
	if done == nil {
		return false
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-done:
		return true
	case <-timer.C:
		return false
	}
}

func (s *Service) metricLoginStatus(id int64) string {
	var status string
	s.repo.DB().Model(&LoginSession{}).Where("id = ?", id).Select("status").Scan(&status)
	return status
}

func (s *Service) metricManualPhase(id int64) string {
	var phase string
	s.repo.DB().Model(&LoginSession{}).Where("id = ?", id).Select("phase").Scan(&phase)
	return phase
}

func (s *Service) metricManualConfirmed(id int64) bool {
	var confirmed int8
	s.repo.DB().Model(&LoginSession{}).Where("id = ?", id).Select("manual_confirm").Scan(&confirmed)
	return confirmed == 1
}

// finalizeMetricManualSessionAfterCleanup is the only automatic release path.
// It is called by the owning worker after viewer/page/context cleanup, or by
// that same process after a transient DB failure once its done channel closed.
func (s *Service) finalizeMetricManualSessionAfterCleanup(id int64, failureNote string) error {
	return s.repo.DB().Transaction(func(tx *gorm.DB) error {
		var row LoginSession
		if err := tx.Select("id", "tenant_id", "target_account_id", "status", "phase", "manual_confirm", "note", "expires_at", "worker_id").
			Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", id).Take(&row).Error; err != nil {
			return err
		}
		if row.Status != LoginStatusWaiting && row.Status != LoginStatusScanned {
			return nil
		}
		updates := map[string]any{"updated_at": time.Now()}
		switch {
		case row.Phase == LoginPhaseManualSaving && row.ManualConfirm == 1:
			updates["status"] = LoginStatusSuccess
			updates["account_id"] = row.TargetAccountID
			updates["note"] = "登录态已保存"
		case row.Phase == LoginPhaseManualSaving && row.ManualConfirm == 0 && row.Note == manualDirectCloseNote:
			updates["status"] = LoginStatusCancelled
			updates["note"] = "用户直接关闭,未保存登录态"
		case row.Phase == LoginPhaseManualSaving:
			updates["status"] = LoginStatusFailed
			updates["note"] = "保存登录态过程异常中断,本次未保存"
		case row.Phase == LoginPhaseManualBrowse && !time.Now().Before(row.ExpiresAt):
			updates["status"] = LoginStatusExpired
			updates["note"] = "手动操作已超时,本次登录态未保存"
		case row.Phase == LoginPhaseManualBrowse:
			updates["status"] = LoginStatusFailed
			if failureNote == "" {
				failureNote = "手动平台窗口异常结束,本次登录态未保存"
			}
			updates["note"] = truncateNote(failureNote, 480)
		default:
			return ErrManualSessionBusy
		}
		res := tx.Model(&LoginSession{}).
			Where("id = ? AND status = ? AND phase = ? AND manual_confirm = ? AND worker_id = ?",
				id, row.Status, row.Phase, row.ManualConfirm, row.WorkerID).
			Updates(updates)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return ErrManualSessionBusy
		}
		return nil
	})
}

// DiscardAccountBrowserContexts removes cached cloud contexts after an
// external credential replacement so the next AI platform operation restores
// only the newly committed candidate.
func (s *Service) DiscardAccountBrowserContexts(accountID int64) error {
	if accountID <= 0 || s.browser == nil {
		return nil
	}
	return s.browser.DiscardAllAccountContexts(accountID)
}
