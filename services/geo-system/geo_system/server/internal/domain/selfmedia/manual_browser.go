package selfmedia

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-rod/rod"
	"go.uber.org/zap"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/yuanxujie/geo-system/internal/domain/platform"
	"github.com/yuanxujie/geo-system/internal/domain/platform/browserkit"
	"github.com/yuanxujie/geo-system/internal/domain/platformaccount"
	"github.com/yuanxujie/geo-system/internal/domain/publish"
)

const (
	manualBrowserSessionTTL  = 30 * time.Minute
	manualWorkerDrainTimeout = 15 * time.Second
	manualSessionStaleAfter  = 30 * time.Second
	manualSessionCleanupNote = "stale-manual-session-cleanup-draining"
)

var (
	ErrManualSessionConflict  = errors.New("该账号已在另一个窗口打开")
	ErrAccountPublishing      = errors.New("该账号正在自动发文,请等待发布完成后再打开平台")
	ErrManualSessionBusy      = errors.New("正在保存登录态,请稍候")
	ErrManualSessionExpiring  = errors.New("会话即将超时,请重新打开平台后再保存")
	ErrManualBrowserNotReady  = errors.New("平台页面正在准备中,请稍候")
	ErrManualCredentialReject = errors.New("登录态校验失败")
)

// CreateManualBrowserSession 用账号稳定浏览器身份打开平台后台。会话落库后才检查 running:
// 发布认领侧同时检查这条 waiting/manual 记录,所以无论谁先提交,同一账号都只会有一个执行方。
func (s *Service) CreateManualBrowserSession(tenantID, userID, accountID int64) (*LoginSession, error) {
	if err := s.EnsureEnabled(tenantID); err != nil {
		return nil, err
	}
	if err := s.requireOnline(tenantID); err != nil {
		return nil, err
	}
	acc, bundle, err := s.accounts.GetWithCookiesForPublish(tenantID, accountID)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	spec, ok := Get(acc.PlatformCode)
	if !ok || !manualBrowserAllowed(spec) {
		return nil, ErrPlatformDisabled
	}
	if isDouyinPlatform(acc.PlatformCode) {
		if s.pyClient == nil || !s.pyClient.Healthy() {
			return nil, errors.New("抖音浏览器环境未就绪,请稍后重试")
		}
	} else if s.provider == nil || !s.provider.Available() {
		return nil, errors.New("浏览器环境未就绪,请稍后重试")
	}
	physicalAccountIDs, err := douyinSafetyAccountIDs(s.db, tenantID, accountID)
	if err != nil {
		return nil, err
	}
	var peerVersion uint64
	if isDouyinPlatform(acc.PlatformCode) && acc.DouyinGroupID > 0 {
		activeIDs, _, err := douyinAccountIDs(s.db, tenantID, accountID)
		if err != nil {
			return nil, err
		}
		for _, id := range activeIDs {
			if id != accountID {
				var peer platformaccount.Account
				if err := s.db.Select("credential_version").Where("tenant_id = ? AND id = ?", tenantID, id).First(&peer).Error; err != nil {
					return nil, err
				}
				peerVersion = peer.CredentialVersion
			}
		}
	}
	// Resolve the current-policy route before creating the DB session. The active
	// browser keeps that route for its lifetime; future sessions may be assigned
	// a different healthy route without invalidating the saved credential.
	proxyURL, proxyID, _, routeErr := s.resolveLoginEgress(tenantID, spec.Code, accountID)
	if routeErr != nil {
		return nil, routeErr
	}

	now := time.Now()
	s.expireManualSessionsForAccount(accountID, now)
	expiresAt := now.Add(manualBrowserSessionTTL)
	sess := &LoginSession{
		TenantID:                      tenantID,
		PlatformCode:                  acc.PlatformCode,
		AccountID:                     accountID,
		TargetAccountID:               accountID,
		ExpectedCredentialVersion:     acc.CredentialVersion,
		ExpectedPeerCredentialVersion: peerVersion,
		ProxyID:                       proxyID,
		Status:                        LoginStatusWaiting,
		Phase:                         LoginPhaseManualBrowse,
		ExpiresAt:                     &expiresAt,
		CreatedBy:                     userID,
		WorkerID:                      newWorkerID(),
	}
	err = s.db.Transaction(func(tx *gorm.DB) error {
		if err := lockDouyinGroupAnchor(tx, tenantID, accountID); err != nil {
			return err
		}
		var locked platformaccount.Account
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Select("id").Where("id = ? AND (tenant_id = ? OR (tenant_id = 0 AND is_public_pool = 1))", accountID, tenantID).First(&locked).Error; err != nil {
			return err
		}
		var desktopActive int64
		if err := tx.Table("desktop_login_sessions").
			Where("target_account_id IN ? AND mode IN ? AND status IN ?", physicalAccountIDs,
				[]string{"relogin", "open"}, []string{"waiting_credentials", "uploaded", "validating", "confirmation_required"}).
			Count(&desktopActive).Error; err != nil {
			return err
		}
		if desktopActive > 0 {
			return ErrManualSessionConflict
		}
		var manualActive int64
		if err := tx.Model(&LoginSession{}).
			Where("target_account_id IN ? AND status = ? AND phase IN ?", physicalAccountIDs, LoginStatusWaiting,
				[]string{LoginPhaseManualBrowse, LoginPhaseManualSaving}).Count(&manualActive).Error; err != nil {
			return err
		}
		if manualActive > 0 {
			return ErrManualSessionConflict
		}
		var running int64
		if err := tx.Model(&publish.Record{}).
			Where("account_id IN ? AND status = ?", physicalAccountIDs, publish.StatusRunning).
			Count(&running).Error; err != nil {
			return err
		}
		if running > 0 {
			return ErrAccountPublishing
		}
		return tx.Create(sess).Error
	})
	if err != nil {
		if isUniqueConstraintError(err) {
			return nil, ErrManualSessionConflict
		}
		return nil, err
	}

	bgCtx, cancel := context.WithDeadline(s.rootCtx, expiresAt)
	var once sync.Once
	safeCancel := func() { once.Do(cancel) }
	s.registerLoginRuntime(sess.ID, bgCtx, safeCancel)
	s.manualDoneMu.Lock()
	s.manualDone[sess.ID] = make(chan struct{})
	s.manualDoneMu.Unlock()
	if isDouyinPlatform(acc.PlatformCode) {
		go s.runManualBrowserWorkerPy(bgCtx, safeCancel, *sess, *bundle, spec, proxyURL)
	} else {
		go s.runManualBrowserWorker(bgCtx, safeCancel, *sess, *acc, *bundle, spec, proxyURL)
	}
	s.attachLoginNetworkRoute(sess)
	return sess, nil
}

func (s *Service) runManualBrowserWorker(
	ctx context.Context,
	cancel context.CancelFunc,
	sess LoginSession,
	acc platformaccount.Account,
	bundle platform.CookieBundle,
	spec Spec,
	proxyURL string,
) {
	defer s.finishManualWorker(sess.ID)
	defer cancel()
	defer s.unregisterLoginRuntime(sess.ID)
	defer func() {
		if r := recover(); r != nil {
			s.log.Error("selfmedia manual browser worker panic",
				zap.Int64("session", sess.ID),
				zap.String("event", recoveredPanicEvent),
				zap.String("panic_type", recoveredPanicType(r)))
			if !s.isManualCleanupDraining(sess.ID) {
				s.setLoginFailed(sess.ID, manualBrowserPanicMessage)
			}
		}
	}()

	if proxyURL == "" && s.proxyRequiredForTenant(acc.TenantID) {
		s.setLoginFailed(sess.ID, errNoProxy)
		return
	}
	pageSession, err := s.provider.NewPageForAccount(acc.ID, proxyURL)
	if err != nil {
		s.setLoginFailed(sess.ID, "打开浏览器失败: "+err.Error())
		return
	}
	failureNote := ""
	timedOut := false
	defer func() {
		if s.isManualCleanupDraining(sess.ID) {
			return
		}
		switch {
		case failureNote != "":
			s.setLoginFailed(sess.ID, failureNote)
		case timedOut:
			s.setManualBrowserExpired(sess.ID)
		}
	}()
	defer func() {
		cancel()
		if !s.waitSessionViewers(sess.ID, manualViewerDrainTimeout) {
			s.log.Warn("selfmedia manual viewers did not drain before cleanup",
				zap.Int64("session", sess.ID), zap.Int64("account", acc.ID), zap.Int64("proxy", sess.ProxyID))
		}
		// Unconfirmed pages may contain temporary cookies/storage that must never
		// be reused. Drop only this account context; other accounts sharing the
		// same proxy Chromium remain untouched.
		if !s.isManualConfirmed(sess.ID) {
			if discardErr := s.discardBrowserAccountContext(acc.ID, proxyURL); discardErr != nil {
				s.log.Warn("selfmedia discard manual account context failed",
					zap.Int64("session", sess.ID), zap.Int64("account", acc.ID), zap.Int64("proxy", sess.ProxyID), zap.Error(discardErr))
				pageSession.Release()
			}
			return
		}
		pageSession.Release()
	}()
	platform.CapLoginViewport(pageSession.Page())

	s.sessionPagesMu.Lock()
	s.sessionPages[sess.ID] = pageSession.Page()
	s.sessionPagesMu.Unlock()
	defer func() {
		s.sessionPagesMu.Lock()
		delete(s.sessionPages, sess.ID)
		s.sessionPagesMu.Unlock()
	}()

	page := pageSession.Page().Context(ctx)
	if err := browserkit.ApplyCookies(page.Timeout(8*time.Second), bundle); err != nil {
		failureNote = "还原账号 Cookie 失败: " + err.Error()
		return
	}
	targetURL := strings.TrimSpace(spec.HomeURL)
	if targetURL == "" {
		targetURL = spec.LoginURL
	}
	var removeStorageInjection func() error
	if parsed, err := url.Parse(targetURL); err == nil && parsed.Scheme != "" && parsed.Host != "" {
		origin := parsed.Scheme + "://" + parsed.Host
		removeStorageInjection, err = browserkit.InjectStorageOnNewDocument(page.Timeout(8*time.Second), origin, bundle)
		if err != nil {
			s.log.Warn("selfmedia manual browser storage injection setup failed",
				zap.Int64("session", sess.ID), zap.Error(err))
		}
	}
	if err := rod.Try(func() { page.Timeout(20 * time.Second).MustNavigate(targetURL) }); err != nil {
		// 页面已经交给 viewer。重站导航超时不结束会话,用户仍可看到加载进度并继续操作。
		s.log.Warn("selfmedia manual browser navigate slow or failed",
			zap.Int64("session", sess.ID), zap.String("platform", spec.Code), zap.Error(err))
	}
	if removeStorageInjection != nil {
		if err := removeStorageInjection(); err != nil {
			s.log.Warn("selfmedia remove initial storage injection failed", zap.Int64("session", sess.ID), zap.Error(err))
		}
	}

	<-ctx.Done()
	if s.loginStatus(sess.ID) == LoginStatusWaiting {
		if time.Now().After(sess.ExpiresAt.UTC()) {
			timedOut = true
		} else if s.manualSessionPhase(sess.ID) == LoginPhaseManualBrowse {
			// 非用户关闭/保存且未到期，只可能是服务停机；清理后释放数据库账号槽。
			failureNote = "服务重启导致手动操作中断,本次登录态未保存"
		}
	}
}

// GetManualBrowserSession 单查手动浏览会话,并保持 tenant 隔离。
func (s *Service) GetManualBrowserSession(tenantID, id int64) (*LoginSession, error) {
	var sess LoginSession
	err := s.db.Where("id = ? AND tenant_id = ?", id, tenantID).First(&sess).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if !isManualBrowserPhase(sess.Phase) {
		return nil, ErrNotFound
	}
	s.attachLoginNetworkRoute(&sess)
	return &sess, nil
}

// SaveManualBrowserSession 收集完整状态并做平台 Cookie 门槛校验。失败会把阶段退回 manual_browse,
// 浏览器和原凭据均保留;成功只替换凭据与健康状态,随后释放浏览器。
func (s *Service) SaveManualBrowserSession(tenantID, id int64) (*LoginSession, error) {
	sess, err := s.GetManualBrowserSession(tenantID, id)
	if err != nil {
		return nil, err
	}
	if sess.Status != LoginStatusWaiting {
		return nil, ErrNotFound
	}
	if sess.ExpiresAt == nil || time.Until(*sess.ExpiresAt) <= 45*time.Second {
		return nil, ErrManualSessionExpiring
	}
	res := s.db.Model(&LoginSession{}).
		Where("id = ? AND tenant_id = ? AND status = ? AND phase = ?", id, tenantID, LoginStatusWaiting, LoginPhaseManualBrowse).
		Updates(map[string]any{"phase": LoginPhaseManualSaving, "updated_at": time.Now()})
	if res.Error != nil {
		return nil, res.Error
	}
	if res.RowsAffected == 0 {
		return nil, ErrManualSessionBusy
	}
	if !s.pauseSessionViewers(id, manualViewerDrainTimeout) {
		s.log.Warn("selfmedia manual viewers did not stop before credential validation",
			zap.Int64("session", id), zap.Int64("tenant", tenantID), zap.Int64("account", sess.TargetAccountID), zap.Int64("proxy", sess.ProxyID))
	}
	restoreBrowse := func() {
		result := s.db.Model(&LoginSession{}).
			Where("id = ? AND tenant_id = ? AND status = ? AND phase = ?", id, tenantID, LoginStatusWaiting, LoginPhaseManualSaving).
			Updates(map[string]any{"phase": LoginPhaseManualBrowse, "updated_at": time.Now()})
		if result.Error == nil && result.RowsAffected > 0 && !s.resumeSessionViewers(id) {
			s.log.Warn("selfmedia manual viewer session could not resume after validation failure",
				zap.Int64("session", id), zap.Int64("tenant", tenantID), zap.Int64("account", sess.TargetAccountID))
		}
	}

	spec, ok := Get(sess.PlatformCode)
	if !ok || !manualBrowserAllowed(spec) {
		restoreBrowse()
		return nil, ErrPlatformDisabled
	}
	targetURL := strings.TrimSpace(spec.HomeURL)
	if targetURL == "" {
		targetURL = spec.LoginURL
	}
	ctx, cancel := context.WithTimeout(s.rootCtx, 35*time.Second)
	defer cancel()
	var bundle platform.CookieBundle
	var sohuIdentity manualSohuIdentity
	if isDouyinPlatform(sess.PlatformCode) {
		col, collectErr := s.pyClient.CollectLogin(ctx, strconv.FormatInt(id, 10))
		if collectErr != nil {
			restoreBrowse()
			return nil, fmt.Errorf("%w: 收集抖音登录态失败", ErrManualCredentialReject)
		}
		if !col.Complete {
			restoreBrowse()
			return nil, fmt.Errorf("%w: 抖音登录尚未完成，请在页面中登录后再保存", ErrManualCredentialReject)
		}
		bundle = fromPyCookieBundle(col.Bundle)
	} else {
		page := s.GetSessionPage(id)
		if page == nil {
			restoreBrowse()
			return nil, ErrManualBrowserNotReady
		}
		p := page.Context(ctx)
		if sess.PlatformCode == "sohu" {
			// Preserve the selected child editor and its currentAccount. The
			// platform home navigation can discard that identity before capture.
			sohuIdentity, err = readManualSohuIdentity(p.Timeout(10 * time.Second))
			if err != nil {
				restoreBrowse()
				return nil, err
			}
		} else if err := rod.Try(func() { p.Timeout(20 * time.Second).MustNavigate(targetURL) }); err != nil {
			restoreBrowse()
			return nil, fmt.Errorf("返回平台主页失败,请稍后重试: %w", err)
		}
		bundle, err = collectBundle(p.Timeout(15*time.Second), targetURL)
		if err != nil {
			restoreBrowse()
			return nil, fmt.Errorf("%w: 收集登录态失败: %v", ErrManualCredentialReject, err)
		}
		if sess.PlatformCode == "sohu" {
			if err := bindManualSohuCredential(&bundle, sohuIdentity); err != nil {
				restoreBrowse()
				return nil, err
			}
		}
	}
	if err := validateManualCredentialBundle(bundle, spec); err != nil {
		restoreBrowse()
		return nil, err
	}
	if isDouyinPlatform(sess.PlatformCode) {
		proxyURL, routeErr := s.proxyURLForAccount(tenantID, sess.TargetAccountID, sess.PlatformCode)
		if routeErr != nil {
			restoreBrowse()
			return nil, routeErr
		}
		if err := s.validateLoginCandidate(ctx, id, tenantID, sess.TargetAccountID, spec, bundle, proxyURL); err != nil {
			restoreBrowse()
			return nil, fmt.Errorf("%w: %s", ErrManualCredentialReject, err.Error())
		}
	}
	subjectHash := ""
	if sess.PlatformCode == "sohu" {
		subjectHash = platformaccount.HashPlatformSubject("sohu", sohuIdentity.SubjectID)
	}
	now := time.Now()
	err = s.db.Transaction(func(tx *gorm.DB) error {
		if err := lockDouyinGroupAnchor(tx, tenantID, sess.TargetAccountID); err != nil {
			return err
		}
		if _, err := s.accounts.CommitCredentialCandidateInTx(tx, platformaccount.CommitCredentialCandidateInput{
			TenantID: tenantID, AccountID: sess.TargetAccountID, PlatformCode: sess.PlatformCode,
			ExpectedVersion: sess.ExpectedCredentialVersion, Bundle: bundle,
			Status: platformaccount.StatusHealthy, Note: "手动操作已保存登录态",
			PlatformSubjectHash: subjectHash, AllowUnverifiedSubject: sess.PlatformCode != "sohu",
		}); err != nil {
			return fmt.Errorf("保存账号登录态失败: %w", err)
		}
		if isDouyinPlatform(sess.PlatformCode) && sess.ExpectedPeerCredentialVersion > 0 {
			ids, _, err := douyinAccountIDs(tx, tenantID, sess.TargetAccountID)
			if err != nil {
				return err
			}
			for _, peerID := range ids {
				if peerID == sess.TargetAccountID {
					continue
				}
				if _, err := s.accounts.CommitCredentialCandidateInTx(tx, platformaccount.CommitCredentialCandidateInput{
					TenantID: tenantID, AccountID: peerID, PlatformCode: otherDouyinPlatform(sess.PlatformCode),
					ExpectedVersion: sess.ExpectedPeerCredentialVersion, Bundle: bundle,
					Status: platformaccount.StatusHealthy, Note: "手动操作已保存登录态", AllowUnverifiedSubject: true,
				}); err != nil {
					return fmt.Errorf("保存关联抖音账号登录态失败: %w", err)
				}
			}
		}
		res := tx.Model(&LoginSession{}).
			Where("id = ? AND tenant_id = ? AND status = ? AND phase = ?", id, tenantID, LoginStatusWaiting, LoginPhaseManualSaving).
			Updates(map[string]any{
				"manual_confirm": 1,
				"note":           "登录态已保存,正在关闭浏览器",
				"updated_at":     now,
			})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return ErrManualSessionBusy
		}
		return nil
	})
	if err != nil {
		restoreBrowse()
		return nil, err
	}
	s.cancelSessionWorker(id)
	if !s.waitManualWorker(id, manualWorkerDrainTimeout) {
		s.log.Warn("selfmedia manual worker cleanup exceeded deadline after credentials committed",
			zap.Int64("session", id), zap.Int64("tenant", tenantID), zap.Int64("account", sess.TargetAccountID), zap.Int64("proxy", sess.ProxyID))
		_ = s.discardAllBrowserAccountContexts(sess.TargetAccountID)
	}
	if err := s.markManualSessionSaved(id, tenantID, sess.TargetAccountID); err != nil {
		var current LoginSession
		if qerr := s.db.Where("id = ? AND tenant_id = ?", id, tenantID).First(&current).Error; qerr == nil &&
			current.Status == LoginStatusSuccess && current.ManualConfirm == 1 {
			return &current, nil
		}
		return nil, err
	}
	return s.GetManualBrowserSession(tenantID, id)
}

// CloseManualBrowserSession 丢弃页面内的状态变化并释放浏览器。保存阶段不允许被另一请求打断。
func (s *Service) CloseManualBrowserSession(tenantID, id int64) error {
	sess, err := s.GetManualBrowserSession(tenantID, id)
	if err != nil {
		return err
	}
	if sess.Status == LoginStatusWaiting {
		res := s.db.Model(&LoginSession{}).
			Where("id = ? AND tenant_id = ? AND status = ? AND phase = ?", id, tenantID, LoginStatusWaiting, LoginPhaseManualBrowse).
			Updates(map[string]any{
				"phase":      LoginPhaseManualSaving,
				"note":       "正在直接关闭,本次登录态不会保存",
				"updated_at": time.Now(),
			})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return ErrManualSessionBusy
		}
		s.cancelSessionWorker(id)
		if !s.waitManualWorker(id, manualWorkerDrainTimeout) {
			s.log.Warn("selfmedia manual worker cleanup exceeded deadline while closing",
				zap.Int64("session", id), zap.Int64("tenant", tenantID), zap.Int64("account", sess.TargetAccountID), zap.Int64("proxy", sess.ProxyID))
			_ = s.discardAllBrowserAccountContexts(sess.TargetAccountID)
		}
		if err := s.markManualSessionClosed(id, tenantID); err != nil {
			var current LoginSession
			if qerr := s.db.Where("id = ? AND tenant_id = ?", id, tenantID).First(&current).Error; qerr == nil &&
				current.Status == LoginStatusCancelled {
				return nil
			}
			return err
		}
		return nil
	}
	s.cancelSessionWorker(id)
	return nil
}

func validateManualCredentialBundle(bundle platform.CookieBundle, spec Spec) error {
	if len(bundle.Cookies) == 0 {
		return fmt.Errorf("%w: 未检测到 Cookie,请确认已登录平台", ErrManualCredentialReject)
	}
	if missing := bundleMissingCookies(bundle, spec.RequiredCookieNames); len(missing) > 0 {
		return fmt.Errorf("%w: 缺少必需 Cookie:%s", ErrManualCredentialReject, strings.Join(missing, "、"))
	}
	if len(spec.AuthCookieNames) > 0 && !bundleHasAnyNamedCookie(bundle, spec.AuthCookieNames) {
		return fmt.Errorf("%w: 未检测到有效鉴权 Cookie,请重新登录后再保存", ErrManualCredentialReject)
	}
	return nil
}

func bundleHasAnyNamedCookie(bundle platform.CookieBundle, names []string) bool {
	wanted := make(map[string]struct{}, len(names))
	for _, name := range names {
		wanted[name] = struct{}{}
	}
	for _, cookie := range bundle.Cookies {
		if _, ok := wanted[cookie.Name]; ok && strings.TrimSpace(cookie.Value) != "" {
			return true
		}
	}
	return false
}

func isManualBrowserPhase(phase string) bool {
	return phase == LoginPhaseManualBrowse || phase == LoginPhaseManualSaving
}

// ActiveManualBrowserSession returns only lifecycle metadata for the current
// account window; credentials and proxy secrets never leave the service.
func (s *Service) ActiveManualBrowserSession(tenantID, accountID int64) *LoginSession {
	var sess LoginSession
	err := s.db.Where("tenant_id = ? AND target_account_id = ? AND status = ? AND phase IN ?",
		tenantID, accountID, LoginStatusWaiting, []string{LoginPhaseManualBrowse, LoginPhaseManualSaving}).
		Order("id DESC").First(&sess).Error
	if err != nil {
		return nil
	}
	return &sess
}

// manualBrowserAllowed 只控制用户手动打开/保存平台后台。待验收平台可先开放
// 登录和 dry-run，正式发布仍由 Spec.Enabled 的调度与执行门禁严格限制。
func manualBrowserAllowed(spec Spec) bool {
	return spec.Enabled || spec.LoginEnabled
}

func isUniqueConstraintError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "duplicate entry") || strings.Contains(msg, "unique constraint") ||
		strings.Contains(msg, "duplicate key")
}

func (s *Service) cancelSessionWorker(id int64) {
	s.cancelLoginRuntime(id)
}

func (s *Service) discardBrowserAccountContext(accountID int64, proxyURL string) error {
	discarder, ok := s.provider.(platform.AccountContextDiscarder)
	if !ok || discarder == nil {
		return errors.New("browser provider does not support account context discard")
	}
	return discarder.DiscardAccountContext(accountID, proxyURL)
}

func (s *Service) discardAllBrowserAccountContexts(accountID int64) error {
	discarder, ok := s.provider.(platform.AccountContextDiscarder)
	if !ok || discarder == nil {
		return errors.New("browser provider does not support account context discard")
	}
	return discarder.DiscardAllAccountContexts(accountID)
}

// DiscardAccountBrowserContexts removes cached cloud contexts after an
// external credential replacement. The next operation must rebuild its
// context from the newly committed bundle instead of inheriting stale state.
func (s *Service) DiscardAccountBrowserContexts(accountID int64) error {
	if accountID <= 0 {
		return nil
	}
	return s.discardAllBrowserAccountContexts(accountID)
}

func (s *Service) manualSessionPhase(id int64) string {
	var phase string
	s.db.Model(&LoginSession{}).Where("id = ?", id).Select("phase").Scan(&phase)
	return phase
}

func (s *Service) isManualCleanupDraining(id int64) bool {
	var count int64
	err := s.db.Model(&LoginSession{}).
		Where("id = ? AND status = ? AND note = ?", id, LoginStatusWaiting, manualSessionCleanupNote).
		Count(&count).Error
	// A read failure cannot prove cleanup is absent. Keep the account slot
	// fail-closed and let the reconciler terminalize it after worker drain.
	return err != nil || count > 0
}

func (s *Service) finishManualWorker(id int64) {
	s.manualDoneMu.Lock()
	done := s.manualDone[id]
	if done != nil {
		close(done)
	}
	s.manualDoneMu.Unlock()
	// Keep the closed channel while the database slot is still waiting. It is
	// the in-process proof consumed by waitManualWorker before that slot may be
	// terminalized. A missing channel can mean another server instance owns the
	// browser, so absence must never be interpreted as successful drain.
	if s.loginStatus(id) != LoginStatusWaiting {
		s.manualDoneMu.Lock()
		delete(s.manualDone, id)
		s.manualDoneMu.Unlock()
	}
}

func (s *Service) waitManualWorker(id int64, timeout time.Duration) bool {
	s.manualDoneMu.Lock()
	done := s.manualDone[id]
	s.manualDoneMu.Unlock()
	if done == nil {
		return false
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-done:
		s.manualDoneMu.Lock()
		if s.manualDone[id] == done {
			delete(s.manualDone, id)
		}
		s.manualDoneMu.Unlock()
		return true
	case <-timer.C:
		return false
	}
}

func (s *Service) markManualSessionSaved(id, tenantID, accountID int64) error {
	res := s.db.Model(&LoginSession{}).
		Where("id = ? AND tenant_id = ? AND status = ? AND phase = ? AND manual_confirm = 1",
			id, tenantID, LoginStatusWaiting, LoginPhaseManualSaving).
		Where("worker_id = '' OR worker_id NOT LIKE ?", "account-operation:%").
		Updates(map[string]any{
			"status":     LoginStatusSuccess,
			"account_id": accountID,
			"note":       "登录态已保存",
			"updated_at": time.Now(),
		})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return ErrManualSessionBusy
	}
	return nil
}

func (s *Service) markManualSessionClosed(id, tenantID int64) error {
	res := s.db.Model(&LoginSession{}).
		Where("id = ? AND tenant_id = ? AND status = ? AND phase = ? AND manual_confirm = 0",
			id, tenantID, LoginStatusWaiting, LoginPhaseManualSaving).
		Where("worker_id = '' OR worker_id NOT LIKE ?", "account-operation:%").
		Updates(map[string]any{
			"status":     LoginStatusCancelled,
			"note":       "用户直接关闭,未保存登录态",
			"updated_at": time.Now(),
		})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return ErrManualSessionBusy
	}
	return nil
}

func (s *Service) expireManualSessionsForAccount(accountID int64, now time.Time) {
	_, _, _, err := s.reconcileStaleManualBrowserSessions(accountID, now)
	if err != nil {
		s.log.Warn("selfmedia reconcile account manual sessions failed",
			zap.Int64("account", accountID), zap.Error(err))
		return
	}
}

// expireStaleManualBrowserSessions 释放超时或已确认保存却未收尾的数据库账号槽。
func (s *Service) expireStaleManualBrowserSessions() {
	_, saved, expired, err := s.reconcileStaleManualBrowserSessions(0, time.Now())
	if err != nil {
		s.log.Warn("selfmedia reconcile stale manual sessions failed", zap.Error(err))
		return
	}
	if saved > 0 || expired > 0 {
		s.log.Warn("selfmedia reconciled stale manual sessions",
			zap.Int64("saved", saved), zap.Int64("expired", expired))
	}
}

// reconcileStaleManualBrowserSessions is idempotent and only terminalizes
// sessions whose business result is already known: committed saves older than
// the cleanup grace period, or unconfirmed sessions past expires_at. Candidates
// stay waiting/manual_saving while their browser worker drains, so another
// publisher cannot claim the account before the old browser has stopped.
func (s *Service) reconcileStaleManualBrowserSessions(accountID int64, now time.Time) (ids []int64, saved, expiredCount int64, err error) {
	var candidates []int64
	err = s.db.Transaction(func(tx *gorm.DB) error {
		eligible := tx.Model(&LoginSession{}).
			Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("status = ?", LoginStatusWaiting).
			Where("worker_id = '' OR worker_id NOT LIKE ?", "account-operation:%").
			Where(`(
				(manual_confirm = 1 AND phase = ? AND updated_at <= ?) OR
				(manual_confirm = 0 AND phase IN ? AND expires_at IS NOT NULL AND expires_at <= ?)
			)`, LoginPhaseManualSaving, now.Add(-manualSessionStaleAfter),
				[]string{LoginPhaseManualBrowse, LoginPhaseManualSaving}, now)
		if accountID > 0 {
			eligible = eligible.Where("target_account_id = ?", accountID)
		}
		if err := eligible.Pluck("id", &candidates).Error; err != nil || len(candidates) == 0 {
			return err
		}
		return tx.Model(&LoginSession{}).
			Where("id IN ? AND status = ?", candidates, LoginStatusWaiting).
			Where("worker_id = '' OR worker_id NOT LIKE ?", "account-operation:%").
			UpdateColumns(map[string]any{
				"phase": LoginPhaseManualSaving,
				"note":  manualSessionCleanupNote,
			}).Error
	})
	if err != nil || len(candidates) == 0 {
		return nil, 0, 0, err
	}
	drained := make([]int64, 0, len(candidates))
	for _, id := range candidates {
		s.cancelSessionWorker(id)
		if !s.waitManualWorker(id, manualWorkerDrainTimeout) {
			s.log.Warn("selfmedia stale manual worker cleanup exceeded deadline",
				zap.Int64("session", id), zap.Int64("account", accountID))
			// Cancellation plus elapsed time is not proof that the browser stopped.
			// Keep the durable slot waiting/fail-closed; a later reconciliation may
			// finish it after the worker exits, otherwise an operator must inspect it.
			continue
		}
		drained = append(drained, id)
	}
	if len(drained) == 0 {
		return candidates, 0, 0, nil
	}

	err = s.db.Transaction(func(tx *gorm.DB) error {
		confirmed := tx.Model(&LoginSession{}).
			Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id IN ? AND status = ? AND phase = ? AND note = ? AND manual_confirm = 1 AND updated_at <= ?",
				drained, LoginStatusWaiting, LoginPhaseManualSaving, manualSessionCleanupNote, now.Add(-manualSessionStaleAfter)).
			Where("worker_id = '' OR worker_id NOT LIKE ?", "account-operation:%")
		if accountID > 0 {
			confirmed = confirmed.Where("target_account_id = ?", accountID)
		}
		var confirmedIDs []int64
		if err := confirmed.Pluck("id", &confirmedIDs).Error; err != nil {
			return err
		}
		if len(confirmedIDs) > 0 {
			res := tx.Model(&LoginSession{}).Where("id IN ? AND status = ?", confirmedIDs, LoginStatusWaiting).
				Updates(map[string]any{
					"status":     LoginStatusSuccess,
					"account_id": gorm.Expr("target_account_id"),
					"note":       "登录态已保存（异常收尾自动恢复）",
					"updated_at": now,
				})
			if res.Error != nil {
				return res.Error
			}
			saved = res.RowsAffected
			ids = append(ids, confirmedIDs...)
		}

		expired := tx.Model(&LoginSession{}).
			Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id IN ? AND status = ? AND phase = ? AND note = ? AND manual_confirm = 0 AND expires_at IS NOT NULL AND expires_at <= ?",
				drained, LoginStatusWaiting, LoginPhaseManualSaving, manualSessionCleanupNote, now).
			// System dry-run/health leases are fail-closed. A missed heartbeat
			// cannot prove that the old browser operation stopped, so only an
			// operator may clear an orphan after confirming the owner is gone.
			Where("worker_id = '' OR worker_id NOT LIKE ?", "account-operation:%")
		if accountID > 0 {
			expired = expired.Where("target_account_id = ?", accountID)
		}
		var expiredIDs []int64
		if err := expired.Pluck("id", &expiredIDs).Error; err != nil {
			return err
		}
		if len(expiredIDs) > 0 {
			res := tx.Model(&LoginSession{}).Where("id IN ? AND status = ?", expiredIDs, LoginStatusWaiting).
				Updates(map[string]any{
					"status":     LoginStatusExpired,
					"note":       "手动操作已超时,未保存登录态",
					"updated_at": now,
				})
			if res.Error != nil {
				return res.Error
			}
			expiredCount = res.RowsAffected
			ids = append(ids, expiredIDs...)
		}
		return nil
	})
	return ids, saved, expiredCount, err
}

// recoverInterruptedManualSaves runs before this process starts any manual
// workers. A missing local handle does not prove another server instance (or a
// detached browser it launched) has stopped, so every inherited waiting slot
// becomes a non-expiring operator guard instead of being auto-terminalized.
func (s *Service) recoverInterruptedManualSaves() {
	now := time.Now()
	if err := s.db.Model(&LoginSession{}).
		Where("status = ? AND phase IN ?", LoginStatusWaiting, []string{LoginPhaseManualBrowse, LoginPhaseManualSaving}).
		Where("worker_id = '' OR worker_id NOT LIKE ?", "account-operation:%").
		Updates(map[string]any{
			"phase":      LoginPhaseManualSaving,
			"expires_at": nil,
			"worker_id":  gorm.Expr("CONCAT('account-operation:manual-orphan:', id)"),
			"note":       "服务重启后无法证明旧浏览器已停止；账号保持锁定等待运维确认",
			"updated_at": now,
		}).Error; err != nil {
		s.log.Warn("selfmedia preserve interrupted manual browser guards failed", zap.Error(err))
	}
}

func (s *Service) setManualBrowserExpired(id int64) {
	s.db.Model(&LoginSession{}).Where("id = ? AND status = ? AND phase IN ? AND manual_confirm = 0",
		id, LoginStatusWaiting, []string{LoginPhaseManualBrowse, LoginPhaseManualSaving}).
		Where("worker_id = '' OR worker_id NOT LIKE ?", "account-operation:%").Updates(map[string]any{
		"status":     LoginStatusExpired,
		"note":       "手动操作已超时,未保存登录态",
		"updated_at": time.Now(),
	})
}
