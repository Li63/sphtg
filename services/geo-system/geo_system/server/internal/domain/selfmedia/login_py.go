package selfmedia

import (
	"context"
	"strconv"
	"time"

	"go.uber.org/zap"

	"github.com/yuanxujie/geo-system/internal/domain/browserengine"
	"github.com/yuanxujie/geo-system/internal/domain/platform"
	"github.com/yuanxujie/geo-system/internal/infra/pybrowser"
)

// usePythonLogin 登录是否走 Python(跟随自媒体动作引擎 flag);未注入路由/不健康均回落 go。
func (s *Service) usePythonLogin(tenantID int64, platformCode string) bool {
	return s.engineRouter != nil && s.pyClient != nil &&
		s.engineRouter.UsePython(browserengine.ActionSelfmedia, tenantID, platformCode)
}

// runLoginWorkerPy 是 runLoginWorker 的 engine=python 对应实现:登录浏览器/screencast 全在
// geo-pybrowser(login.py 状态机),Go 这边只做编排——开会话、轮询登录态、收尾 collect、复用
// 既有 saveAccountFromLogin 落 platform_accounts。viewer 由 handler 经 ProxyViewer 反代到 Python。
//
// 与 runLoginWorker 等价的关键不变量(逐条对齐):
//   - 用 -sessID 作 pseudo accountID 隔离登录上下文(Python account_id 字段);
//   - auth cookie 任一非空即登录(login.py 据 AuthCookieNames 判 logged_in),叠加 manual_confirm;
//   - 落库门槛:RequiredCookieNames 必须全齐(login.py collect 的 complete 已据此判定);
//   - ctx 取消区分「用户取消(cancelled)/超时(expired)」;退出时 CloseLogin 释放 Python 浏览器。
func (s *Service) runLoginWorkerPy(ctx context.Context, cancel context.CancelFunc, sessID, tenantID, userID int64, spec Spec, targetAccountID int64, expectedCredentialVersion uint64, proxyURL string, loginProxyID int64) {
	defer cancel()
	defer s.unregisterLoginRuntime(sessID)
	defer func() {
		if r := recover(); r != nil {
			s.log.Error("selfmedia login(python) worker panic",
				zap.Int64("session", sessID),
				zap.String("event", recoveredPanicEvent),
				zap.String("panic_type", recoveredPanicType(r)))
			s.setLoginFailed(sessID, loginWorkerPanicMessage)
		}
	}()

	pySessID := strconv.FormatInt(sessID, 10)
	// 退出即关 Python 登录会话(幂等):释放浏览器上下文,无论成功/失败/取消/超时。
	defer func() {
		cctx, cc := context.WithTimeout(context.Background(), 10*time.Second)
		defer cc()
		_ = s.pyClient.CloseLogin(cctx, pySessID)
	}()

	s.log.Info("selfmedia login(python) worker started", zap.Int64("session", sessID),
		zap.String("platform", spec.Code), zap.Bool("with_proxy", proxyURL != ""))

	// 开 Python 登录会话(Python 后台 worker 开浏览器导航登录页 + 暴露 viewer)。
	args := pybrowser.LoginOpenArgs{
		SessionID:              pySessID,
		PlatformCode:           spec.Code,
		LoginURL:               spec.LoginURL,
		HomeURL:                spec.HomeURL,
		AuthCookieNames:        spec.AuthCookieNames,
		RequiredCookieNames:    spec.RequiredCookieNames,
		ProxyURL:               proxyURL,
		AccountID:              -sessID,
		CollectPlatformSubject: subjectAwareLoginRequired(spec.Code),
	}
	if _, err := s.pyClient.OpenLogin(ctx, args); err != nil {
		s.setLoginFailed(sessID, "打开浏览器失败: "+err.Error())
		return
	}

	ticker := time.NewTicker(1500 * time.Millisecond)
	defer ticker.Stop()
	confirmForwarded := false
	for {
		select {
		case <-ctx.Done():
			if s.loginStatus(sessID) == LoginStatusCancelled {
				return
			}
			s.setLoginExpired(sessID)
			return
		case <-ticker.C:
			// 用户点「我已完成登录」→ 转达 Python 一次(放宽 auth cookie 判定)。
			if !confirmForwarded && s.isManualConfirmed(sessID) {
				if _, err := s.pyClient.ConfirmLogin(ctx, pySessID); err == nil {
					confirmForwarded = true
				}
			}
			st, err := s.pyClient.GetLoginStatus(ctx, pySessID)
			if err != nil {
				continue // 瞬时不可达:下轮重试(超时/取消由 ctx 分支兜底)
			}
			if !st.LoggedIn {
				continue
			}
			// 收尾:抓全量登录态;complete=false(RequiredCookieNames 未全齐)则继续等。
			col, err := s.pyClient.CollectLogin(ctx, pySessID)
			if err != nil {
				continue
			}
			if !col.Complete || len(col.Bundle.Cookies) == 0 {
				s.log.Debug("selfmedia login(python) bundle incomplete, keep waiting",
					zap.Int64("session", sessID), zap.String("platform", spec.Code), zap.Strings("missing", col.Missing))
				continue
			}
			// Do not persist a Baijiahao cookie bundle without its verified
			// editor author, even if an older Python executor reports it complete.
			if !pythonLoginSubjectReady(spec.Code, col.PlatformSubject) {
				s.log.Debug("selfmedia login(python) author identity pending",
					zap.Int64("session", sessID), zap.String("platform", spec.Code))
				continue
			}
			bundle := fromPyCookieBundle(col.Bundle)
			if err := s.validateLoginCandidate(ctx, sessID, tenantID, targetAccountID, spec, bundle, proxyURL); err != nil {
				s.setLoginFailed(sessID, err.Error())
				return
			}
			s.db.Model(&LoginSession{}).Where("id = ?", sessID).Update("phase", LoginPhaseFinalizing)
			// col.AccountName:Python collect 时抓到的平台真实账号显示名(extract_account_name_generic);
			// 非空则覆盖占位名作账号备注,实现「登录后自动以真实昵称为备注」。
			accID, err := s.completeLoginWithBundle(sessID, tenantID, userID, spec, bundle, targetAccountID, expectedCredentialVersion, loginProxyID, col.AccountName, col.PlatformSubject)
			if err != nil {
				s.setLoginFailed(sessID, "保存账号失败: "+err.Error())
				return
			}
			s.log.Info("selfmedia login(python) success", zap.Int64("session", sessID),
				zap.String("platform", spec.Code), zap.Int64("account", accID))
			return
		}
	}
}

func pythonLoginSubjectReady(platformCode, platformSubject string) bool {
	return platformCode != "baijiahao" || baijiahaoSubjectPattern.MatchString(platformSubject)
}

// fromPyCookieBundle 把 Python 回传的 CookieBundle 转回 platform.CookieBundle(落库 / 注入复用)。
// 是 pypublisher.toCookieBundle 的反向;storage camelCase 字段在 pybrowser DTO 已对齐。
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
		partitionKey := ""
		switch key := c.PartitionKey.(type) {
		case string:
			partitionKey = key
		case map[string]any:
			partitionKey, _ = key["topLevelSite"].(string)
		}
		out.Cookies = append(out.Cookies, platform.Cookie{
			Name:         c.Name,
			Value:        c.Value,
			Domain:       c.Domain,
			Path:         c.Path,
			Secure:       c.Secure,
			HttpOnly:     c.HttpOnly,
			Expires:      c.Expires,
			SameSite:     c.SameSite,
			PartitionKey: partitionKey,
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
