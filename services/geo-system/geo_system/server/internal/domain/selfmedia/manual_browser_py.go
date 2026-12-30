package selfmedia

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"go.uber.org/zap"

	"github.com/yuanxujie/geo-system/internal/domain/platform"
	"github.com/yuanxujie/geo-system/internal/infra/pybrowser"
)

// Douyin login and health checks use the Python browser. Reopening the saved
// credential in the Go browser can show the QR login page even while the
// publishing browser proves that the same credential is healthy. Keep manual
// browsing on the same engine and account fingerprint as publishing.
func (s *Service) runManualBrowserWorkerPy(
	ctx context.Context, cancel context.CancelFunc, sess LoginSession,
	bundle platform.CookieBundle, spec Spec, proxyURL string,
) {
	defer s.finishManualWorker(sess.ID)
	defer cancel()
	defer s.unregisterLoginRuntime(sess.ID)
	pyID := strconv.FormatInt(sess.ID, 10)
	defer func() {
		closeCtx, done := context.WithTimeout(context.Background(), 10*time.Second)
		defer done()
		_ = s.pyClient.CloseLogin(closeCtx, pyID)
	}()
	defer func() {
		if r := recover(); r != nil {
			s.log.Error("selfmedia manual browser(python) worker panic",
				zap.Int64("session", sess.ID), zap.String("panic_type", recoveredPanicType(r)))
			s.setLoginFailed(sess.ID, manualBrowserPanicMessage)
		}
	}()

	initial, origins, err := douyinManualOpenBundle(bundle, spec)
	if err != nil {
		s.setLoginFailed(sess.ID, err.Error())
		return
	}
	seed := sess.TargetAccountID
	if raw := strings.TrimSpace(bundle.Extra["fingerprint_seed"]); raw != "" {
		if saved, parseErr := strconv.ParseInt(raw, 10, 64); parseErr == nil && saved != 0 {
			seed = saved
		}
	}
	opened, err := s.pyClient.OpenLogin(ctx, pybrowser.LoginOpenArgs{
		SessionID:           pyID,
		PlatformCode:        spec.Code,
		LoginURL:            spec.LoginURL,
		HomeURL:             spec.HomeURL,
		AuthCookieNames:     spec.AuthCookieNames,
		RequiredCookieNames: spec.RequiredCookieNames,
		ProxyURL:            proxyURL,
		AccountID:           -sess.ID,
		FingerprintSeed:     seed,
		AllowedOrigins:      origins,
		InitialBundle:       &initial,
	})
	if err != nil {
		s.setLoginFailed(sess.ID, "还原抖音登录态失败，请重试: "+err.Error())
		return
	}
	if !opened.AuthenticatedOpen {
		s.setLoginFailed(sess.ID, "抖音浏览器服务版本过旧，无法还原账号，请先更新浏览器服务")
		return
	}

	ticker := time.NewTicker(3 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			if s.loginStatus(sess.ID) != LoginStatusWaiting {
				return
			}
			if sess.ExpiresAt != nil && !time.Now().Before(*sess.ExpiresAt) {
				s.setManualBrowserExpired(sess.ID)
			} else if s.manualSessionPhase(sess.ID) == LoginPhaseManualBrowse {
				s.setLoginFailed(sess.ID, "服务中断，手动操作未保存")
			}
			return
		case <-ticker.C:
			status, statusErr := s.pyClient.GetLoginStatus(ctx, pyID)
			if statusErr != nil {
				continue
			}
			if (status.Status == "failed" || status.Status == "expired") &&
				s.manualSessionPhase(sess.ID) == LoginPhaseManualBrowse {
				s.setLoginFailed(sess.ID, "抖音浏览器会话已结束，请重新打开")
				return
			}
		}
	}
}

// Authenticated open is restricted to Douyin origins. Unrelated cookies from
// the login browser are intentionally excluded from the manual viewer.
func douyinManualOpenBundle(bundle platform.CookieBundle, spec Spec) (pybrowser.CookieBundle, []string, error) {
	if bundle.SchemaVersion != 2 {
		return pybrowser.CookieBundle{}, nil, errors.New("抖音登录态格式过旧，请重新登录账号")
	}
	filtered := bundle
	filtered.Cookies = nil
	filtered.Origins = nil
	if !douyinOrigin(bundle.PrimaryOrigin) {
		filtered.PrimaryOrigin = "https://creator.douyin.com"
		filtered.LocalStorage = nil
		filtered.SessionStorage = nil
	}
	allowed := map[string]struct{}{
		"https://creator.douyin.com": {},
		"https://douyin.com":         {},
		"https://www.douyin.com":     {},
	}
	allowed[douyinCanonicalOrigin(filtered.PrimaryOrigin)] = struct{}{}
	for _, cookie := range bundle.Cookies {
		if cookie.Domain != "" && !douyinHost(cookie.Domain) {
			continue
		}
		if cookie.PartitionKey != "" {
			if !douyinOrigin(cookie.PartitionKey) {
				continue
			}
			allowed[douyinCanonicalOrigin(cookie.PartitionKey)] = struct{}{}
		}
		filtered.Cookies = append(filtered.Cookies, cookie)
	}
	for _, origin := range bundle.Origins {
		if !douyinOrigin(origin.Origin) {
			continue
		}
		filtered.Origins = append(filtered.Origins, origin)
		allowed[douyinCanonicalOrigin(origin.Origin)] = struct{}{}
	}
	if missing := bundleMissingCookies(filtered, spec.RequiredCookieNames); len(missing) > 0 {
		return pybrowser.CookieBundle{}, nil, fmt.Errorf("抖音登录态缺少必要凭据（%s），请重新登录账号", strings.Join(missing, "、"))
	}
	origins := make([]string, 0, len(allowed))
	for origin := range allowed {
		origins = append(origins, origin)
	}
	sort.Strings(origins)
	return toCookieBundle(filtered), origins, nil
}

func douyinOrigin(raw string) bool {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	return err == nil && parsed.Scheme == "https" && parsed.Port() == "" && douyinHost(parsed.Hostname())
}

func douyinCanonicalOrigin(raw string) string {
	parsed, _ := url.Parse(strings.TrimSpace(raw))
	return "https://" + strings.ToLower(parsed.Hostname())
}

func douyinHost(raw string) bool {
	host := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(raw)), ".")
	return host == "douyin.com" || strings.HasSuffix(host, ".douyin.com")
}
