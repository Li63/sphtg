package metric

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"time"

	"go.uber.org/zap"

	"github.com/yuanxujie/geo-system/internal/domain/browserengine"
	"github.com/yuanxujie/geo-system/internal/domain/metric/rule"
	"github.com/yuanxujie/geo-system/internal/domain/platform"
	"github.com/yuanxujie/geo-system/internal/infra/pybrowser"
)

// SetEngineRouting 注入浏览器引擎路由(纯新增)。未注入时交互式登录恒走 go(行为不变)。
// 与 metric.Scheduler.SetEngineRouting 平行:那个管 Ask 选路,这个管登录会话选路。
func (s *Service) SetEngineRouting(c *pybrowser.Client, r *browserengine.Resolver) {
	s.pyClient = c
	s.engineRouter = r
}

// runLoginWorkerPy 是 CreateLoginSession 内联 go 工作协程的 engine=python 对应实现:登录浏览器
// 与 screencast 全在 geo-pybrowser(login.py 状态机),Go 这边只编排——开会话、轮询登录态、收尾
// collect、复用既有 saveAccountFromLogin 落 platform_accounts。viewer 由 ViewerWS 经 ProxyViewer
// 反代到 Python。
//
// 与 go 路径的差异(测评 metric_rules 无 auth_cookie_names 字段,登录态判定本是 selector 驱动,
// 而 login.py 是 cookie 驱动):故 Python 端 auth/required cookie 名留空,登录态主要靠用户点
// 「我已登录」(manual_confirm,转达 Python ConfirmLogin),与 go 路径的 ManualConfirm 兜底一致;
// 「我已通过验证」转达 Python CaptchaSolved。Phase 字符串与 metric LoginPhase 同名,直接回写供前端轮询。
func (s *Service) runLoginWorkerPy(ctx context.Context, cancel context.CancelFunc, sess *LoginSession, userID int64, r *rule.Rule, targetAccountID int64) {
	defer cancel()
	defer s.unregisterLoginRuntime(sess.ID)
	defer func() {
		if rec := recover(); rec != nil {
			s.log.Error("metric login(python) worker panic recovered",
				zap.Int64("session", sess.ID), zap.Any("panic", rec))
			_ = s.repo.SetLoginSessionStatus(context.Background(), sess.ID,
				LoginStatusFailed, fmt.Sprintf("内部异常: %v", rec), 0)
		}
	}()

	pySessID := strconv.FormatInt(sess.ID, 10)
	// 退出即关 Python 登录会话(幂等):无论成功/失败/取消/超时都释放浏览器上下文。
	defer func() {
		cctx, cc := context.WithTimeout(context.Background(), 10*time.Second)
		defer cc()
		_ = s.pyClient.CloseLogin(cctx, pySessID)
	}()

	proxyURL := s.resolveLoginSessionProxyURL(ctx, sess)
	if loginSessionLostAssignedProxy(sess, proxyURL) {
		_ = s.repo.SetLoginSessionStatus(ctx, sess.ID, LoginStatusFailed, ErrProxyUnavailable.Error(), 0)
		return
	}
	s.log.Info("metric login(python) worker started",
		zap.Int64("session", sess.ID), zap.String("platform", sess.PlatformCode),
		zap.Bool("with_proxy", proxyURL != ""))

	fingerprintSeed := s.resolveLoginFingerprintSeed(sess.TenantID, targetAccountID, sess.ID)
	args := pybrowser.LoginOpenArgs{
		SessionID:       pySessID,
		PlatformCode:    sess.PlatformCode,
		LoginURL:        r.LoginURL,
		HomeURL:         r.HomeURL,
		ProxyURL:        proxyURL,
		AccountID:       -sess.ID,
		FingerprintSeed: fingerprintSeed,
	}
	// metric 登录只下发整条规则 DSL，由 Python 被动检测登录态与可编辑 composer。
	// ProbeQuestion 字段为兼容旧 sidecar 契约继续保留零值；登录流程绝不发送测试问题。
	if raw, mErr := json.Marshal(r); mErr == nil {
		args.Rule = raw
	}
	if _, err := s.pyClient.OpenLogin(ctx, args); err != nil {
		_ = s.repo.SetLoginSessionStatus(ctx, sess.ID, LoginStatusFailed,
			truncateNote("打开浏览器失败: "+err.Error(), 460), 0)
		return
	}

	ticker := time.NewTicker(1500 * time.Millisecond)
	defer ticker.Stop()
	confirmForwarded := false
	captchaForwarded := false
	lastPhase := ""
	for {
		select {
		case <-ctx.Done():
			// 取消(用户关 modal,CancelLoginSession 已置 cancelled)与超时区分。
			if cerr := ctx.Err(); cerr == context.DeadlineExceeded {
				_ = s.repo.SetLoginSessionStatus(context.Background(), sess.ID, LoginStatusExpired, "登录超时", 0)
			}
			return
		case <-ticker.C:
			// 转达用户「我已登录」/「我已通过验证」到 Python(各一次)。
			if fresh, err := s.repo.ReloadLoginSession(ctx, sess.ID); err == nil && fresh != nil {
				if !confirmForwarded && fresh.ManualConfirm == 1 {
					if _, e := s.pyClient.ConfirmLogin(ctx, pySessID); e == nil {
						confirmForwarded = true
					}
				}
				if !captchaForwarded && fresh.CaptchaSolved == 1 {
					if _, e := s.pyClient.CaptchaSolved(ctx, pySessID); e == nil {
						captchaForwarded = true
					}
				}
			}
			st, err := s.pyClient.GetLoginStatus(ctx, pySessID)
			if err != nil {
				continue // 瞬时不可达:下轮重试(超时/取消由 ctx 分支兜底)
			}
			// Phase 同名透传,供前端轮询切视图(interactive_login/probing/captcha_pending/finalizing)。
			if st.Phase != "" && st.Phase != lastPhase {
				_ = s.repo.SetLoginSessionPhase(ctx, sess.ID, st.Phase)
				lastPhase = st.Phase
			}
			if !st.LoggedIn {
				continue
			}
			col, err := s.pyClient.CollectLogin(ctx, pySessID)
			if err != nil {
				continue
			}
			if !col.Complete || len(col.Bundle.Cookies) == 0 {
				continue // cookie 还没写全,下一轮再收
			}
			_ = s.repo.SetLoginSessionPhase(ctx, sess.ID, LoginPhaseFinalizing)
			savedBundle := fromPyCookieBundle(col.Bundle)
			if fingerprintSeed != 0 {
				if savedBundle.Extra == nil {
					savedBundle.Extra = map[string]string{}
				}
				savedBundle.Extra["fingerprint_seed"] = strconv.FormatInt(fingerprintSeed, 10)
			}
			accID, err := s.saveAccountFromLogin(ctx, sess.TenantID, userID, sess.PlatformCode, savedBundle, targetAccountID, sess.ExpectedCredentialVersion, col.AccountName)
			if err != nil {
				_ = s.repo.SetLoginSessionStatus(ctx, sess.ID, LoginStatusFailed, "保存账号失败: "+err.Error(), 0)
				return
			}
			_ = s.repo.SetLoginSessionStatus(ctx, sess.ID, LoginStatusSuccess, "", accID)
			s.log.Info("metric login(python) success",
				zap.Int64("session", sess.ID), zap.String("platform", sess.PlatformCode), zap.Int64("account", accID))
			return
		}
	}
}

// fromPyCookieBundle 把 Python 回传的 CookieBundle 转回 platform.CookieBundle(落库 / 注入复用)。
func fromPyCookieBundle(b pybrowser.CookieBundle) platform.CookieBundle {
	out := platform.CookieBundle{
		SchemaVersion:  b.SchemaVersion,
		Domain:         b.Domain,
		PrimaryOrigin:  b.PrimaryOrigin,
		Extra:          b.Extra,
		LocalStorage:   b.LocalStorage,
		SessionStorage: b.SessionStorage,
		BrowserVersion: b.BrowserVersion,
		RuleVersion:    b.RuleVersion,
	}
	if b.ExpiresAt != "" {
		if t, err := time.Parse(time.RFC3339, b.ExpiresAt); err == nil {
			out.ExpiresAt = t
		}
	}
	for _, c := range b.Cookies {
		out.Cookies = append(out.Cookies, platform.Cookie{
			Name:     c.Name,
			Value:    c.Value,
			Domain:   c.Domain,
			Path:     c.Path,
			Secure:   c.Secure,
			HttpOnly: c.HttpOnly,
			Expires:  c.Expires,
			SameSite: c.SameSite,
		})
	}
	if b.CapturedAt != "" {
		out.CapturedAt, _ = time.Parse(time.RFC3339, b.CapturedAt)
	}
	for _, origin := range b.Origins {
		out.Origins = append(out.Origins, platform.StorageOrigin{Origin: origin.Origin,
			LocalStorage: origin.LocalStorage, SessionStorage: origin.SessionStorage})
	}
	return out
}
