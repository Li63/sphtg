package selfmedia

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-rod/rod"
	"go.uber.org/zap"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/yuanxujie/geo-system/internal/domain/platform"
	"github.com/yuanxujie/geo-system/internal/domain/platformaccount"
)

// loginSessionTTL 交互式登录给 15min(用户找手机/收验证码/扫码)。
const loginSessionTTL = 15 * time.Minute

var baijiahaoSubjectPattern = regexp.MustCompile(`^[0-9a-f]{32}\.[0-9a-f]{64}$`)
var toutiaoSubjectPattern = regexp.MustCompile(`^[1-9][0-9]{0,31}$`)

// CreateLoginSession 创建交互式登录会话并起后台 worker:开 headless 浏览器导航到登录页,
// 通过 viewer(CDP screencast)让用户在前端自助登录;检测到 auth cookie 或用户点「我已完成登录」后
// 收集 cookies 落 platform_accounts。
//
// targetAccountID 区分两种意图(支持同平台多账号):
//   - 0  → 新增账号:登录成功后新建一行(同平台已有账号时自动编号命名),不覆盖已有账号;
//   - >0 → 重新登录:刷新该指定账号的 cookies(登录态失效后原地恢复)。
//     抖音已配对账号同时刷新另一入口,旧单入口在重登时补齐另一入口。
//     须校验目标账号属于本租户且平台一致,防越权刷别家/别平台的账号。
func (s *Service) CreateLoginSession(tenantID, userID int64, platformCode string, targetAccountID int64) (*LoginSession, error) {
	return s.CreateLoginSessionForActor(tenantID, userID, true, platformCode, targetAccountID)
}

// CreateLoginSessionForActor 创建当前 Portal 操作者的登录会话。
// tenantWide=true 用于 org_admin；普通成员重新登录时只能指定自己创建的账号。
func (s *Service) CreateLoginSessionForActor(tenantID, userID int64, tenantWide bool, platformCode string, targetAccountID int64) (*LoginSession, error) {
	if tenantID <= 0 || userID <= 0 {
		return nil, errors.New("tenant_id and user_id required")
	}
	if err := s.EnsureEnabled(tenantID); err != nil {
		return nil, err
	}
	if err := s.requireOnline(tenantID); err != nil {
		return nil, err
	}
	spec, ok := Get(platformCode)
	if !ok || !spec.CanLogin() {
		return nil, ErrPlatformDisabled
	}
	expectedCredentialVersion := uint64(0)
	boundSubjectHash := ""
	expectedPeerCredentialVersion := uint64(0)
	if targetAccountID > 0 {
		acc, err := s.accounts.Get(tenantID, targetAccountID)
		if err != nil {
			return nil, errors.New("目标账号不存在或无权访问")
		}
		if !actorCanAccessOwnedResource(tenantID, userID, tenantWide, acc.TenantID, acc.CreatedBy) {
			return nil, errors.New("目标账号不存在或无权访问")
		}
		if acc.PlatformCode != platformCode {
			return nil, errors.New("目标账号与所选平台不一致")
		}
		expectedCredentialVersion = acc.CredentialVersion
		boundSubjectHash = acc.PlatformSubjectHash
		if isDouyinPlatform(platformCode) {
			ids, _, groupErr := douyinAccountIDs(s.db, tenantID, targetAccountID)
			if groupErr != nil {
				return nil, groupErr
			}
			for _, id := range ids {
				if id != targetAccountID {
					var peer platformaccount.Account
					if err := s.db.Select("credential_version").Where("tenant_id = ? AND id = ?", tenantID, id).First(&peer).Error; err != nil {
						return nil, err
					}
					expectedPeerCredentialVersion = peer.CredentialVersion
				}
			}
		}
	}
	if boundSubjectLoginNeedsPython(spec.Code, boundSubjectHash, s.usePythonLogin(tenantID, platformCode)) {
		return nil, fmt.Errorf("%s账号主体绑定需要 Python 浏览器登录环境", spec.Name)
	}
	if s.provider == nil || !s.provider.Available() {
		return nil, errors.New("浏览器环境未就绪,请稍后重试")
	}
	// 代理登录必须在落库和启动浏览器之前完成分配。会话一旦创建便锁定该代理，
	// 后续 Viewer 重连只重连画面，不允许静默更换出口 IP。
	proxyURL, loginProxyID, _, routeErr := s.resolveLoginEgress(tenantID, spec.Code, targetAccountID)
	if routeErr != nil {
		return nil, routeErr
	}
	exp := time.Now().Add(loginSessionTTL)
	sess := &LoginSession{
		TenantID:                      tenantID,
		PlatformCode:                  platformCode,
		TargetAccountID:               targetAccountID,
		ExpectedCredentialVersion:     expectedCredentialVersion,
		ExpectedPeerCredentialVersion: expectedPeerCredentialVersion,
		ProxyID:                       loginProxyID,
		Status:                        LoginStatusWaiting,
		Phase:                         LoginPhaseInteractive,
		ExpiresAt:                     &exp,
		CreatedBy:                     userID,
		WorkerID:                      newWorkerID(),
	}
	if err := s.db.Create(sess).Error; err != nil {
		return nil, err
	}
	s.attachLoginNetworkRoute(sess)

	bgCtx, cancel := context.WithDeadline(s.rootCtx, exp)
	var once sync.Once
	safeCancel := func() { once.Do(cancel) }
	s.registerLoginRuntime(sess.ID, bgCtx, safeCancel)

	// engine=python(自媒体动作引擎 flag)走 geo-pybrowser 登录;默认/不健康回落 go(行为不变)。
	if s.usePythonLogin(tenantID, platformCode) {
		go s.runLoginWorkerPy(bgCtx, safeCancel, sess.ID, tenantID, userID, spec, targetAccountID, expectedCredentialVersion, proxyURL, loginProxyID)
	} else {
		go s.runLoginWorker(bgCtx, safeCancel, sess.ID, tenantID, userID, spec, targetAccountID, expectedCredentialVersion, proxyURL, loginProxyID)
	}
	return sess, nil
}

func (s *Service) runLoginWorker(ctx context.Context, cancel context.CancelFunc, sessID, tenantID, userID int64, spec Spec, targetAccountID int64, expectedCredentialVersion uint64, proxyURL string, loginProxyID int64) {
	defer cancel()
	defer s.unregisterLoginRuntime(sessID)
	defer func() {
		if r := recover(); r != nil {
			s.log.Error("selfmedia login worker panic",
				zap.Int64("session", sessID),
				zap.String("event", recoveredPanicEvent),
				zap.String("panic_type", recoveredPanicType(r)))
			s.setLoginFailed(sessID, loginWorkerPanicMessage)
		}
	}()

	s.log.Info("selfmedia login worker started", zap.Int64("session", sessID),
		zap.String("platform", spec.Code), zap.Bool("with_proxy", proxyURL != ""))

	// 平台可达性预检(仅直连时):登录页域名 TCP 连不通时(典型:平台 CDN 把服务器出口 IP
	// 拉黑,SYN 直接丢包),chromium 的导航会一直挂起、screencast 永远无帧,用户只能对黑屏
	// 干等到会话超时。这里先拨一次端口快速判死,把「黑屏猜谜」变成明确可诊断的报错。
	// (2026-06-12 CSDN 教训:yunduns CDN 电信簇黑洞了本机,靠 /etc/hosts 钉到可达节点恢复;
	// host:port 走 Go 解析器,与 chromium 一样吃 /etc/hosts,预检结论和浏览器行为一致。
	// 走代理时跳过:直连拨测测的不是浏览器实际路径,代理本身的健康由代理池 HealthSweep 把关。)
	if addr := loginURLAddr(spec.LoginURL); addr != "" && proxyURL == "" {
		conn, derr := net.DialTimeout("tcp", addr, 5*time.Second)
		if derr != nil {
			s.log.Warn("selfmedia login platform unreachable",
				zap.Int64("session", sessID), zap.String("platform", spec.Code),
				zap.String("addr", addr), zap.Error(derr))
			s.setLoginFailed(sessID, fmt.Sprintf("服务器无法连接 %s(%s):平台或其 CDN 可能屏蔽了服务器 IP,请联系管理员排查网络", spec.Name, addr))
			return
		}
		_ = conn.Close()
	}

	// 用负数 pseudo accountID(= -sessID)隔离登录浏览器上下文,避免与真实账号/其它会话串 cookie。
	pageSess, err := s.provider.NewPageForAccount(-sessID, proxyURL)
	if err != nil {
		s.setLoginFailed(sessID, "打开浏览器失败: "+err.Error())
		return
	}
	defer pageSess.Release()
	page := pageSess.Page().Context(ctx)

	// 登录是人来操作的:把视口收窄到登录友好尺寸(避免指纹池 2560×1440 让二维码/输入框
	// 在 viewer 里缩得太小)。必须在暴露给 viewer 之前做。
	platform.CapLoginViewport(pageSess.Page())

	// 立即暴露页面给 viewer —— **必须在 Navigate 之前**(2026-06-12 CSDN 卡"正在连接
	// 远程浏览器…"二修的真根因)。rod 的 page.Navigate 默认阻塞等导航完成;CSDN 登录页
	// passport.csdn.net 是反爬/三方统计/长连接很多的重页面,生产 headless 负载下 Navigate
	// 可能卡到 ctx deadline(本地 245ms 是假象、测不出)。若 page 在 Navigate 之后才暴露,
	// 这期间 sessionPages 为空 → 前端 viewer WS 拿到 nil(409)→ 无限重连、画面一直黑屏 +
	// "正在连接远程浏览器…"。所以先暴露 about:blank,viewer 秒连(connected=true),用户看
	// 着 CSDN 页加载;about:blank→CSDN 跨进程导航致 screencast 静默死亡由 viewer watchdog
	// 截图兜底 + 重启自愈。
	s.sessionPagesMu.Lock()
	s.sessionPages[sessID] = pageSess.Page()
	s.sessionPagesMu.Unlock()
	defer func() {
		s.sessionPagesMu.Lock()
		delete(s.sessionPages, sessID)
		s.sessionPagesMu.Unlock()
	}()

	// 导航到登录页(带超时,卡/失败都不阻断 worker):页面已暴露给 viewer,用户能在画面里看
	// 加载过程并自助操作,cookie 轮询照常判定登录成功。绝不再用裸 page.Navigate 同步阻塞
	// 到 deadline(那正是卡死根因);也不 setLoginFailed —— 页面可交互,导航慢≠登录失败。
	if err := rod.Try(func() { page.Timeout(20 * time.Second).MustNavigate(spec.LoginURL) }); err != nil {
		s.log.Warn("selfmedia login navigate slow or failed (page already exposed for viewer)",
			zap.Int64("session", sessID), zap.String("platform", spec.Code), zap.Error(err))
	}
	// 不再额外 page.WaitLoad():CSDN passport 这类页 load 事件可能永不触发(实测生产
	// Navigate 卡满超时、本地 245ms 测不出),等它只会再阻塞一个超时周期、白白推迟 cookie
	// 轮询开始。Navigate 已发起、chromium 仍在后台加载、viewer 持续显示加载过程,下面
	// ticker 每 1.5s 轮询 auth cookie 即可判定登录成功——不依赖 load 事件。

	ticker := time.NewTicker(1500 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			// 取消(用户关弹窗)与超时区分:取消时状态已被 CancelLoginSession 置 cancelled。
			if s.loginStatus(sessID) == LoginStatusCancelled {
				return
			}
			s.setLoginExpired(sessID)
			return
		case <-ticker.C:
			// cookie 轮询/收尾抓取都时间盒(与 viewer 四修同因):页面处于「导航黑洞挂起」
			// 状态时 page.Cookies/Eval 可能永不返回,无超时会卡死整个轮询循环——用户即使
			// 已登录成功也永远等不到判定。超时返回错误按「未登录/没抓到」处理,下轮再试。
			loggedIn := hasAnyCookie(pageSess.Page().Timeout(5*time.Second), spec.AuthCookieNames)
			if !loggedIn && s.isManualConfirmed(sessID) {
				loggedIn = true
			}
			if !loggedIn {
				continue
			}
			// 收尾:收集完整登录态(cookies + storage)。
			bundle, err := collectBundle(pageSess.Page().Timeout(15*time.Second), spec.HomeURL)
			if err != nil || len(bundle.Cookies) == 0 {
				if err != nil {
					s.log.Warn("selfmedia collect bundle failed, retry", zap.Int64("session", sessID), zap.Error(err))
				}
				continue // cookie 可能还没写全,下一轮再收
			}
			// 落库门槛:平台声明的必需 cookie 必须全齐(防把「检测信号已出现但会话 cookie
			// 还没写全」或「用户误点已完成登录」的残缺登录态存进账号,首次发文即失败)。
			if missing := bundleMissingCookies(bundle, spec.RequiredCookieNames); len(missing) > 0 {
				s.log.Debug("selfmedia login bundle incomplete, keep waiting",
					zap.Int64("session", sessID), zap.String("platform", spec.Code), zap.Strings("missing", missing))
				continue
			}
			if err := s.validateLoginCandidate(ctx, sessID, tenantID, targetAccountID, spec, bundle, proxyURL); err != nil {
				s.setLoginFailed(sessID, err.Error())
				return
			}
			s.db.Model(&LoginSession{}).Where("id = ?", sessID).Update("phase", LoginPhaseFinalizing)
			// go-rod 回落路径不抓平台显示名(displayName 留空 → 回落占位/编号名);真实账号昵称
			// 由默认的 Python 登录路径(login_py.go,extract_account_name_generic)抓取并落库。
			accID, err := s.completeLoginWithBundle(sessID, tenantID, userID, spec, bundle, targetAccountID, expectedCredentialVersion, loginProxyID, "", "")
			if err != nil {
				s.setLoginFailed(sessID, "保存账号失败: "+err.Error())
				return
			}
			s.log.Info("selfmedia login success", zap.Int64("session", sessID), zap.String("platform", spec.Code), zap.Int64("account", accID))
			return
		}
	}
}

// validateLoginCandidate checks the collected credential on the same Python
// browser path used by online publishing, before it can replace an account.
func (s *Service) validateLoginCandidate(ctx context.Context, sessionID, tenantID, targetAccountID int64, spec Spec, bundle platform.CookieBundle, proxyURL string) error {
	if s.pyClient == nil || !s.pyClient.Healthy() {
		return errors.New("登录态无法确认：Python 浏览器引擎不可用，请稍后重试")
	}
	accountID := targetAccountID
	if accountID <= 0 {
		accountID = -sessionID
	}
	account := &platform.Account{ID: accountID, TenantID: tenantID, PlatformCode: spec.Code, Cookies: bundle}
	report, err := s.pyClient.HealthAccountWithProxy(ctx, toAccountDTO(account), proxyURL)
	if err != nil {
		return errors.New("登录态无法确认：平台或浏览器暂不可用，请稍后重试")
	}
	if report.OK && accountStatusFromHealthReport(report.Status) == platformaccount.StatusHealthy {
		return nil
	}
	switch accountStatusFromHealthReport(report.Status) {
	case platformaccount.StatusExpired:
		return errors.New("登录态校验未通过，请重新完成平台登录")
	case platformaccount.StatusBanned:
		return errors.New("平台账号已被限制，无法保存为正常账号")
	default:
		return errors.New("登录态无法确认：平台未返回有效的已登录证据，请稍后重试")
	}
}

// saveAccountFromLoginTx 是单行凭据写入核心；抖音配对由 saveDouyinPairTx 编排。
//
//   - targetAccountID > 0(重新登录):刷新该指定账号的 cookies,保留其账号名/登录名
//     (写入不触碰 daily_publish_limit,故每日上限也一并保留)。
//     归属与平台一致性已在 CreateLoginSession 校验。
//   - targetAccountID = 0(新增账号):新建一行;同平台已有账号时自动编号命名
//     (百家号 / 百家号 #2 / …),以便同平台多账号在列表/选择器里可区分。
func (s *Service) saveAccountFromLoginTx(tx *gorm.DB, tenantID, userID int64, spec Spec, bundle platform.CookieBundle, targetAccountID int64, expectedCredentialVersion uint64, displayName, platformSubject string) (int64, error) {
	subjectHash, err := loginSubjectHash(spec.Code, bundle, platformSubject)
	if err != nil {
		return 0, err
	}
	accountName := spec.Name
	if targetAccountID > 0 {
		// 重新登录:刷新指定账号,保留用户已认得的展示名/登录名,别覆盖回平台默认名。
		var existing platformaccount.Account
		gerr := tx.Where("tenant_id = ? AND id = ?", tenantID, targetAccountID).First(&existing).Error
		if gerr != nil {
			return 0, gerr
		}
		if existing.AccountName != "" {
			accountName = existing.AccountName
		}
	} else {
		// 新增账号:同平台已有账号时自动编号,避免多账号同名无法分辨。
		accountName = s.nextAccountName(tenantID, spec)
	}
	// 抓到平台真实账号显示名(Python 登录 collect 时取)→ 用它作账号名(= 前端「账号备注」),覆盖
	// 占位/编号名,让账号列表一眼对得上平台真实用户(逐字对齐 metric.saveAccountFromLogin)。
	// 没抓到(displayName 空)则保留占位/原名 —— 绝不把已有备注清成空。
	if dn := strings.TrimSpace(displayName); dn != "" {
		accountName = dn
	}
	if targetAccountID > 0 {
		_, err := s.accounts.CommitCredentialCandidateInTx(tx, platformaccount.CommitCredentialCandidateInput{
			TenantID: tenantID, AccountID: targetAccountID, PlatformCode: spec.Code,
			ExpectedVersion: expectedCredentialVersion, Bundle: bundle,
			Status: platformaccount.StatusHealthy, Note: "登录成功", AllowUnverifiedSubject: !subjectAwareLoginRequired(spec.Code),
			PlatformSubjectHash: subjectHash,
		})
		if err != nil {
			return 0, err
		}
		if strings.TrimSpace(displayName) != "" {
			if err := tx.Model(&platformaccount.Account{}).Where("tenant_id = ? AND id = ?", tenantID, targetAccountID).Update("account_name", accountName).Error; err != nil {
				return 0, err
			}
		}
		return targetAccountID, nil
	}
	accountID, err := s.accounts.CreateCredentialCandidateInTx(tx, tenantID, userID, spec.Code,
		accountName, bundle, platformaccount.StatusHealthy, "登录成功", subjectHash)
	return accountID, err
}

func loginSubjectHash(platformCode string, bundle platform.CookieBundle, platformSubject string) (string, error) {
	if platformCode == "toutiao" {
		if platformSubject == "" {
			return "", nil // Legacy Go login stays unbound and cannot select versioned rules.
		}
		if !toutiaoSubjectPattern.MatchString(platformSubject) {
			return "", errors.New("头条账号主体证据不完整")
		}
		return platformaccount.HashPlatformSubject(platformCode, platformSubject), nil
	}
	if platformCode == "baijiahao" {
		if platformSubject == "" {
			return "", nil // Legacy Go login remains unbound and cannot enter the versioned route.
		}
		if !baijiahaoSubjectPattern.MatchString(platformSubject) {
			return "", errors.New("百家号账号主体证据不完整")
		}
		return platformaccount.HashPlatformSubject(platformCode, platformSubject), nil
	}
	if platformCode != "sohu" {
		return "", nil
	}
	subject := strings.TrimSpace(platformSubject)
	if subject == "" {
		if strings.TrimSpace(bundle.Extra["sohu_target_account_name"]) != "" {
			return "", errors.New("搜狐账号主体证据不完整")
		}
		return "", nil // Legacy unbound accounts cannot enter the versioned Sohu route.
	}
	id, err := strconv.ParseUint(subject, 10, 64)
	if err != nil || id == 0 || strconv.FormatUint(id, 10) != subject || !versionedSohuMatrixTargetBound(&bundle, nil) {
		return "", errors.New("搜狐账号主体证据不完整")
	}
	return platformaccount.HashPlatformSubject(platformCode, subject), nil
}

func subjectAwareLoginRequired(platformCode string) bool {
	return platformCode == "toutiao" || platformCode == "sohu" || platformCode == "baijiahao"
}

func boundSubjectLoginNeedsPython(platformCode, currentHash string, pythonAvailable bool) bool {
	return subjectAwareLoginRequired(platformCode) && currentHash != "" && !pythonAvailable
}

// completeLoginWithBundle commits the credential and success marker together.
// A cancelled or superseded session cannot leave an orphan account behind.
func (s *Service) completeLoginWithBundle(sessID, tenantID, userID int64, spec Spec, bundle platform.CookieBundle, targetAccountID int64, expectedVersion uint64, loginProxyID int64, displayName, platformSubject string) (int64, error) {
	var accountID int64
	err := s.db.Transaction(func(tx *gorm.DB) error {
		var sess LoginSession
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ? AND tenant_id = ? AND status = ?", sessID, tenantID, LoginStatusWaiting).
			First(&sess).Error; err != nil {
			return err
		}
		if sess.TargetAccountID != targetAccountID || sess.PlatformCode != spec.Code || sess.CreatedBy != userID {
			return ErrNotFound
		}
		var err error
		if isDouyinPlatform(spec.Code) {
			accountID, err = s.saveDouyinPairTx(tx, tenantID, userID, spec, bundle, targetAccountID,
				expectedVersion, sess.ExpectedPeerCredentialVersion, loginProxyID, displayName)
		} else {
			accountID, err = s.saveAccountFromLoginTx(tx, tenantID, userID, spec, bundle, targetAccountID, expectedVersion, displayName, platformSubject)
		}
		if err != nil {
			return err
		}
		res := tx.Model(&LoginSession{}).
			Where("id = ? AND tenant_id = ? AND status = ?", sessID, tenantID, LoginStatusWaiting).
			Updates(map[string]any{"status": LoginStatusSuccess, "phase": LoginPhaseFinalizing,
				"account_id": accountID, "note": "", "updated_at": time.Now()})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return ErrNotFound
		}
		return nil
	})
	return accountID, err
}

func (s *Service) saveDouyinPairTx(tx *gorm.DB, tenantID, userID int64, spec Spec, bundle platform.CookieBundle,
	targetAccountID int64, expectedVersion, expectedPeerVersion uint64, loginProxyID int64, displayName string) (int64, error) {
	peerCode := otherDouyinPlatform(spec.Code)
	peerSpec, _ := Get(peerCode)
	var peerID int64
	var groupID int64
	createPeer := targetAccountID == 0
	pairCreatedBy := userID
	pairDailyLimit := 10
	if targetAccountID > 0 {
		if err := lockDouyinGroupAnchor(tx, tenantID, targetAccountID); err != nil {
			return 0, err
		}
		var target platformaccount.Account
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("tenant_id = ? AND id = ? AND platform_code = ?", tenantID, targetAccountID, spec.Code).
			First(&target).Error; err != nil {
			return 0, err
		}
		if target.CreatedBy > 0 {
			pairCreatedBy = target.CreatedBy
		}
		pairDailyLimit = target.DailyPublishLimit
		groupID = target.DouyinGroupID
		if groupID != 0 {
			var peer platformaccount.Account
			err := tx.Where("tenant_id = ? AND douyin_group_id = ? AND platform_code = ?", tenantID, groupID, peerCode).
				First(&peer).Error
			if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
				return 0, err
			}
			if err == nil {
				peerID = peer.ID
				if peer.CredentialVersion != expectedPeerVersion {
					return 0, platformaccount.ErrCredentialConflict
				}
			}
		} else {
			groupID = target.ID
			createPeer = true
		}
	}
	accountID, err := s.saveAccountFromLoginTx(tx, tenantID, userID, spec, bundle, targetAccountID, expectedVersion, displayName, "")
	if err != nil {
		return 0, err
	}
	if groupID == 0 {
		groupID = accountID
	}
	if peerID > 0 {
		_, err = s.accounts.CommitCredentialCandidateInTx(tx, platformaccount.CommitCredentialCandidateInput{
			TenantID: tenantID, AccountID: peerID, PlatformCode: peerCode,
			ExpectedVersion: expectedPeerVersion, Bundle: bundle,
			Status: platformaccount.StatusHealthy, Note: "登录成功", AllowUnverifiedSubject: true,
		})
		if err != nil {
			return 0, err
		}
	} else if createPeer {
		// An old unpaired target gains its missing format. Deliberate deletion
		// of a member from an existing pair is respected on later relogins.
		peerName := strings.TrimSpace(displayName)
		if peerName == "" {
			peerName = s.nextAccountName(tenantID, peerSpec)
		}
		peerID, err = s.accounts.CreateCredentialCandidateInTx(tx, tenantID, pairCreatedBy, peerCode,
			peerName, bundle, platformaccount.StatusHealthy, "登录成功", "")
		if err != nil {
			return 0, err
		}
		if pairDailyLimit != 10 {
			if err := tx.Model(&platformaccount.Account{}).Where("tenant_id = ? AND id = ?", tenantID, peerID).
				Update("daily_publish_limit", pairDailyLimit).Error; err != nil {
				return 0, err
			}
		}
	}
	if err := tx.Model(&platformaccount.Account{}).
		Where("tenant_id = ? AND id IN ?", tenantID, []int64{accountID, peerID}).
		Update("douyin_group_id", groupID).Error; err != nil {
		return 0, err
	}
	if loginProxyID > 0 && s.proxies != nil {
		fixed, err := s.proxyDedicatedMode(tenantID)
		if err != nil {
			return 0, err
		}
		if !fixed {
			if err := s.proxies.SeedSharedBindingInTx(tx, "douyin", groupID, loginProxyID, s.proxyPlatformCap()); err != nil {
				return 0, err
			}
		}
	}
	return accountID, nil
}

// AddAccountByCookie 通过「粘贴 Cookie 文本」新增一个自媒体账号 —— 交互式浏览器登录之外的第二种添加方式。
//
// 智能识别 Cookie-Editor JSON / CookieBundle / document.cookie 字符串 / Netscape / 单 token
// (见 platform.ParseCookieInputForPlatform),无 per-cookie 域名时用平台主域兜底。
// 落库前按 spec.RequiredCookieNames 校验必需 cookie 是否齐全(缺失即报清单,引导用户改用能导出
// HttpOnly cookie 的 Cookie-Editor)。粘贴账号不验证有效性 → status=unknown,由用户随后手动「活性检测」。
func (s *Service) AddAccountByCookie(tenantID, userID int64, platformCode, cookieText, accountName string) (int64, error) {
	spec, ok := Get(strings.TrimSpace(platformCode))
	if !ok {
		return 0, fmt.Errorf("未知平台: %s", platformCode)
	}
	if !spec.CanLogin() {
		return 0, fmt.Errorf("平台「%s」暂未接入,不能添加账号", spec.Name)
	}
	cookieText = strings.TrimSpace(cookieText)
	if cookieText == "" {
		return 0, errors.New("请粘贴 Cookie 内容")
	}
	defaultDomain := spec.HomeURL
	if defaultDomain == "" {
		defaultDomain = spec.LoginURL
	}
	// 先解析校验必需 cookie 是否齐全(给清晰缺失清单),再交给 Save 规范化加密入库。
	bundle, err := platform.ParseCookieInputForPlatform([]byte(cookieText), defaultDomain)
	if err != nil {
		return 0, err
	}
	if missing := bundleMissingCookies(bundle, spec.RequiredCookieNames); len(missing) > 0 {
		return 0, fmt.Errorf("缺少该平台必需的 Cookie:%s。请用 Cookie-Editor 等扩展导出完整 Cookie(含 HttpOnly);浏览器 document.cookie 读不到 HttpOnly 鉴权 Cookie", strings.Join(missing, "、"))
	}
	hadCustomName := strings.TrimSpace(accountName) != ""
	if isDouyinPlatform(spec.Code) {
		name := strings.TrimSpace(accountName)
		if name == "" {
			name = s.nextAccountName(tenantID, spec)
		}
		peerSpec, _ := Get(otherDouyinPlatform(spec.Code))
		peerName := name
		if !hadCustomName {
			peerName = s.nextAccountName(tenantID, peerSpec)
		}
		var primaryID, peerID int64
		err := s.db.Transaction(func(tx *gorm.DB) error {
			var err error
			primaryID, err = s.accounts.CreateCredentialCandidateInTx(tx, tenantID, userID, spec.Code,
				name, bundle, platformaccount.StatusUnknown, "等待登录态验证", "")
			if err != nil {
				return err
			}
			peerID, err = s.accounts.CreateCredentialCandidateInTx(tx, tenantID, userID, peerSpec.Code,
				peerName, bundle, platformaccount.StatusUnknown, "等待登录态验证", "")
			if err != nil {
				return err
			}
			return tx.Model(&platformaccount.Account{}).
				Where("tenant_id = ? AND id IN ?", tenantID, []int64{primaryID, peerID}).
				Update("douyin_group_id", primaryID).Error
		})
		if err != nil {
			return 0, err
		}
		s.verifyCookieAccountAsync(tenantID, primaryID, hadCustomName)
		s.verifyCookieAccountAsync(tenantID, peerID, hadCustomName)
		return primaryID, nil
	}
	in := platformaccount.SaveInput{
		TenantID:            tenantID,
		PlatformCode:        spec.Code,
		AccountName:         strings.TrimSpace(accountName),
		PublishKind:         "browser",
		CookieJSON:          cookieText,
		CookieDefaultDomain: defaultDomain,
		CreatedBy:           userID,
	}
	if in.AccountName == "" {
		in.AccountName = s.nextAccountName(tenantID, spec)
	}
	saved, err := s.accounts.Save(in)
	if err != nil {
		return 0, err
	}
	// 后台 best-effort:用浏览器测试登录(验证 cookie 是否有效)并抓平台真实昵称回落作备注名。
	s.verifyCookieAccountAsync(tenantID, saved.ID, hadCustomName)
	return saved.ID, nil
}

// verifyCookieAccountAsync 后台验证「粘贴 Cookie 添加」的账号:注入 cookie 跑活性检测(测试登录),
// 顺带抓平台真实昵称;用户没自定义备注名时用昵称回落作备注。失败只记日志,不影响账号已落库。
func (s *Service) verifyCookieAccountAsync(tenantID, accountID int64, hadCustomName bool) {
	go func() {
		defer func() {
			if r := recover(); r != nil {
				s.log.Error("selfmedia verifyCookieAccount panic",
					zap.Int64("account", accountID),
					zap.String("event", recoveredPanicEvent),
					zap.String("panic_type", recoveredPanicType(r)))
			}
		}()
		ctx, cancel := context.WithTimeout(context.Background(), 75*time.Second)
		defer cancel()
		rep, err := s.checkHealthWithName(ctx, tenantID, accountID)
		if err != nil {
			s.log.Warn("selfmedia verifyCookieAccount: health check failed", zap.Int64("account", accountID), zap.Error(err))
			return
		}
		if name := strings.TrimSpace(rep.AccountName); rep.OK && rep.Status == platformaccount.StatusHealthy && name != "" && !hadCustomName {
			if e := s.accounts.SetAccountName(tenantID, accountID, name); e != nil {
				s.log.Warn("selfmedia verifyCookieAccount: rename to nickname failed", zap.Int64("account", accountID), zap.Error(e))
			}
		}
	}()
}

// checkHealthWithName 与手动、夜间巡检共用同一只读检测入口。
func (s *Service) checkHealthWithName(ctx context.Context, tenantID, accountID int64) (platform.HealthReport, error) {
	return s.CheckHealth(ctx, tenantID, accountID)
}

// nextAccountName 为同平台「新增账号」生成可区分的显示名:
// 首个账号用平台名(百家号),其后自动编号(百家号 #2、百家号 #3…)。
// 编号取「当前同平台账号数 + 1」,仅作展示标签(非唯一键);查询出错回落平台名,绝不阻断登录。
func (s *Service) nextAccountName(tenantID int64, spec Spec) string {
	rows, _, err := s.accounts.List(platformaccount.ListOpts{
		TenantID:     tenantID,
		PlatformCode: spec.Code,
		Page:         1,
		PageSize:     200,
	})
	if err != nil || len(rows) == 0 {
		return spec.Name
	}
	return fmt.Sprintf("%s #%d", spec.Name, len(rows)+1)
}

// actorCanAccessOwnedResource 是账号与登录会话共用的归属策略。
// tenantWide 仅由可信 handler 根据 org_admin 角色传入；普通成员必须同时匹配租户和创建人。
func actorCanAccessOwnedResource(tenantID, userID int64, tenantWide bool, resourceTenantID, createdBy int64) bool {
	if tenantID <= 0 || resourceTenantID != tenantID {
		return false
	}
	return tenantWide || (userID > 0 && createdBy == userID)
}

func scopeLoginSessionActor(q *gorm.DB, tenantID, userID int64, tenantWide bool) *gorm.DB {
	q = q.Where("tenant_id = ?", tenantID)
	if !tenantWide {
		q = q.Where("created_by = ?", userID)
	}
	return q
}

// GetLoginSession 单查登录会话(管理员兼容入口，强 tenant 隔离)。
func (s *Service) GetLoginSession(tenantID, id int64) (*LoginSession, error) {
	return s.GetLoginSessionForActor(tenantID, 0, true, id)
}

// GetLoginSessionForActor 单查登录会话；普通成员必须是会话创建人。
func (s *Service) GetLoginSessionForActor(tenantID, userID int64, tenantWide bool, id int64) (*LoginSession, error) {
	if tenantID <= 0 || id <= 0 || (!tenantWide && userID <= 0) {
		return nil, ErrNotFound
	}
	var sess LoginSession
	err := scopeLoginSessionActor(s.db.Where("id = ?", id), tenantID, userID, tenantWide).First(&sess).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrNotFound
	}
	if err == nil && isManualBrowserPhase(sess.Phase) {
		return nil, ErrNotFound
	}
	if err == nil {
		s.attachLoginNetworkRoute(&sess)
		if sess.Status == LoginStatusSuccess && sess.AccountID > 0 {
			sess.AccountIDs = []int64{sess.AccountID}
			if isDouyinPlatform(sess.PlatformCode) {
				ids, _, groupErr := douyinAccountIDs(s.db, tenantID, sess.AccountID)
				if groupErr == nil {
					sess.AccountIDs = ids
				} else {
					sess.Note = "账号已保存，但关联入口暂时无法读取，请刷新账号列表核对"
				}
			}
		}
	}
	return &sess, err
}

// ConfirmLoginSession 用户点「我已完成登录」(管理员兼容入口)。
func (s *Service) ConfirmLoginSession(tenantID, id int64) error {
	return s.ConfirmLoginSessionForActor(tenantID, 0, true, id)
}

// ConfirmLoginSessionForActor 置 manual_confirm=1；普通成员只能确认自己的会话。
func (s *Service) ConfirmLoginSessionForActor(tenantID, userID int64, tenantWide bool, id int64) error {
	if tenantID <= 0 || id <= 0 || (!tenantWide && userID <= 0) {
		return ErrNotFound
	}
	res := scopeLoginSessionActor(s.db.Model(&LoginSession{}).Where(
		"id = ? AND status = ? AND phase = ?", id, LoginStatusWaiting, LoginPhaseInteractive,
	), tenantID, userID, tenantWide).
		Update("manual_confirm", 1)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		// 确认按钮允许幂等重试。MySQL 对「manual_confirm 已经是 1」的同值更新可能返回
		// RowsAffected=0；同时 worker 也可能刚好先一步进入 finalizing/success。以上两种情况
		// 都不应向用户误报 404「会话不存在」，只要会话仍属于当前操作者且确认已被接受即可。
		sess, err := s.GetLoginSessionForActor(tenantID, userID, tenantWide, id)
		if err != nil {
			return err
		}
		if loginConfirmationSettled(sess) {
			return nil
		}
		return ErrNotFound
	}
	return nil
}

func loginConfirmationSettled(sess *LoginSession) bool {
	if sess == nil {
		return false
	}
	if sess.Status == LoginStatusSuccess {
		return true
	}
	return sess.Status == LoginStatusWaiting &&
		(sess.ManualConfirm == 1 || sess.Phase == LoginPhaseFinalizing)
}

// CancelLoginSession 关闭登录弹窗(管理员兼容入口)。
func (s *Service) CancelLoginSession(tenantID, id int64) error {
	return s.CancelLoginSessionForActor(tenantID, 0, true, id)
}

// CancelLoginSessionForActor 标 cancelled 并释放浏览器；普通成员只能取消自己的会话。
func (s *Service) CancelLoginSessionForActor(tenantID, userID int64, tenantWide bool, id int64) error {
	sess, err := s.GetLoginSessionForActor(tenantID, userID, tenantWide, id)
	if err != nil {
		return err
	}
	if strings.HasPrefix(strings.TrimSpace(sess.WorkerID), "account-operation:") {
		return ErrManualSessionBusy
	}
	if sess.Status == LoginStatusWaiting {
		res := scopeLoginSessionActor(s.db.Model(&LoginSession{}).Where("id = ? AND status = ?", id, LoginStatusWaiting), tenantID, userID, tenantWide).
			Update("status", LoginStatusCancelled)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			current, err := s.GetLoginSessionForActor(tenantID, userID, tenantWide, id)
			if err != nil {
				return err
			}
			if current.Status != LoginStatusSuccess && current.Status != LoginStatusCancelled {
				return ErrNotFound
			}
		}
	}
	s.cancelLoginRuntime(id)
	return nil
}

// GetSessionPage 取登录会话的页面句柄(viewer WS 用);未就绪/已结束返回 nil。
func (s *Service) GetSessionPage(sessID int64) *rod.Page {
	s.sessionPagesMu.RLock()
	defer s.sessionPagesMu.RUnlock()
	return s.sessionPages[sessID]
}

// ── 小状态写入 helpers ──

func (s *Service) loginStatus(sessID int64) string {
	var st string
	s.db.Model(&LoginSession{}).Where("id = ?", sessID).Select("status").Scan(&st)
	return st
}

func (s *Service) isManualConfirmed(sessID int64) bool {
	var mc int8
	s.db.Model(&LoginSession{}).Where("id = ?", sessID).Select("manual_confirm").Scan(&mc)
	return mc == 1
}

func (s *Service) setLoginFailed(sessID int64, note string) {
	s.db.Model(&LoginSession{}).Where("id = ? AND status NOT IN ?", sessID, []string{LoginStatusSuccess, LoginStatusCancelled}).
		Where("worker_id = '' OR worker_id NOT LIKE ?", "account-operation:%").Updates(map[string]any{
		"status":     LoginStatusFailed,
		"note":       truncate(note, 480),
		"updated_at": time.Now(),
	})
}

func (s *Service) setLoginExpired(sessID int64) {
	s.db.Model(&LoginSession{}).Where("id = ? AND status = ?", sessID, LoginStatusWaiting).
		Where("worker_id = '' OR worker_id NOT LIKE ?", "account-operation:%").Updates(map[string]any{
		"status":     LoginStatusExpired,
		"note":       "登录超时,请重试",
		"updated_at": time.Now(),
	})
}

// loginURLAddr 把登录页 URL 解析成预检用的 host:port(按 scheme 补默认端口)。
// 解析不出来返回空串 —— 预检是兜底诊断,绝不因 URL 形态问题拦下正常登录流程。
func loginURLAddr(loginURL string) string {
	u, err := url.Parse(loginURL)
	if err != nil || u.Hostname() == "" {
		return ""
	}
	port := u.Port()
	if port == "" {
		if u.Scheme == "http" {
			port = "80"
		} else {
			port = "443"
		}
	}
	return net.JoinHostPort(u.Hostname(), port)
}

func newWorkerID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
