package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/yuanxujie/geo-system/internal/app/middleware"
	"github.com/yuanxujie/geo-system/internal/domain/desktoplogin"
	metricrule "github.com/yuanxujie/geo-system/internal/domain/metric/rule"
	"github.com/yuanxujie/geo-system/internal/domain/platformaccount"
	"github.com/yuanxujie/geo-system/internal/domain/selfmedia"
	"gorm.io/gorm"
)

func TestDesktopVersionComparison(t *testing.T) {
	for _, test := range []struct {
		current string
		minimum string
		want    int
	}{
		{"0.1.0", "0.1.0", 0},
		{"v0.2.0", "0.1.9", 1},
		{"0.1.0-beta.1", "0.1.1", -1},
	} {
		if got := compareDesktopVersion(test.current, test.minimum); got != test.want {
			t.Fatalf("compareDesktopVersion(%q, %q)=%d, want %d", test.current, test.minimum, got, test.want)
		}
	}
}

func TestDesktopStoredCredentialErrorSuggestsRelogin(t *testing.T) {
	response := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(response)
	(&DesktopLoginHandler{}).sessionError(ctx, desktoplogin.ErrStoredBundleInvalid)
	if response.Code != http.StatusConflict || !strings.Contains(response.Body.String(), "stored_bundle_invalid") ||
		!strings.Contains(response.Body.String(), "重登") {
		t.Fatalf("stored credential error response: %d %s", response.Code, response.Body.String())
	}
}

func TestDesktopOptionalSubjectPlatformScope(t *testing.T) {
	for _, platform := range []string{"baijiahao", "sohu", "toutiao"} {
		if !desktopOptionalSubjectPlatform(desktoplogin.KindSelfMedia, platform) {
			t.Errorf("%s login should not require an editor identity", platform)
		}
	}
	for _, platform := range []string{"zhihu", "csdn", "weixin_mp"} {
		if desktopOptionalSubjectPlatform(desktoplogin.KindSelfMedia, platform) {
			t.Errorf("%s should keep its existing login contract", platform)
		}
	}
	if desktopOptionalSubjectPlatform(desktoplogin.KindMetric, "baijiahao") {
		t.Fatal("AI login must keep its existing rule")
	}
	for _, platform := range []string{"baijiahao", "sohu", "toutiao"} {
		for _, mode := range []string{desktoplogin.ModeOpen, desktoplogin.ModeRelogin} {
			if !desktopUnverifiedLoginNeedsConfirmation(desktoplogin.KindSelfMedia, platform, mode, "") {
				t.Errorf("%s %s must request author confirmation", platform, mode)
			}
			if desktopUnverifiedLoginNeedsConfirmation(desktoplogin.KindSelfMedia, platform, mode, "verified") {
				t.Errorf("%s %s has verified identity", platform, mode)
			}
		}
		if desktopUnverifiedLoginNeedsConfirmation(desktoplogin.KindSelfMedia, platform, desktoplogin.ModeCreate, "") {
			t.Errorf("%s create needs no original author confirmation", platform)
		}
	}
}

func TestEffectiveDesktopMinimumCannotLowerSafetyFloor(t *testing.T) {
	for configured, want := range map[string]string{
		"":        desktoplogin.DefaultMinimumClient,
		"0.1.0":   desktoplogin.DefaultMinimumClient,
		"0.1.5":   desktoplogin.DefaultMinimumClient,
		"0.1.6":   desktoplogin.DefaultMinimumClient,
		"0.1.7":   desktoplogin.DefaultMinimumClient,
		"0.2.0":   desktoplogin.DefaultMinimumClient,
		"0.2.101": "0.2.101",
		"0.2.102": "0.2.102",
	} {
		if got := effectiveDesktopMinimum(configured); got != want {
			t.Fatalf("effectiveDesktopMinimum(%q)=%q, want %q", configured, got, want)
		}
	}
}

func TestDesktopSessionRoutesAreAlwaysLocal(t *testing.T) {
	handler := &DesktopLoginHandler{}
	for _, kind := range []string{desktoplogin.KindSelfMedia, desktoplogin.KindMetric} {
		locked, proxyID, route, err := handler.resolveDesktopSessionRoute(7, kind, "example", 11)
		if err != nil || locked != desktoplogin.EgressLocal || proxyID != 0 ||
			route.Mode != desktoplogin.EgressLocal || route.RequiresTunnel {
			t.Fatalf("kind=%s locked=%q proxy=%d route=%+v err=%v", kind, locked, proxyID, route, err)
		}
	}
}

func TestLegacyDesktopAccountCheckRequiresLocalClientUpgrade(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/api/v1/desktop/accounts/7/check", nil)

	(&DesktopLoginHandler{}).CheckAccount(ctx)

	if recorder.Code != http.StatusUpgradeRequired || !strings.Contains(recorder.Body.String(), "client_upgrade_required") ||
		!strings.Contains(recorder.Body.String(), "本机 Chrome") {
		t.Fatalf("status=%d body=%s", recorder.Code, recorder.Body.String())
	}
}

func TestDesktopAccountNameRemovesControlsAndBoundsLength(t *testing.T) {
	value := desktopAccountName(" 账号\n\t" + strings.Repeat("名", 140))
	if len([]rune(value)) != 120 || strings.ContainsAny(value, "\r\n\t") {
		t.Fatalf("unexpected normalized name length=%d value=%q", len([]rune(value)), value)
	}
}

func TestDesktopAccountKindsSupportsCombinedSync(t *testing.T) {
	kinds, ok := desktopAccountKinds("")
	if !ok || len(kinds) != 2 || kinds[0] != desktoplogin.KindSelfMedia || kinds[1] != desktoplogin.KindMetric {
		t.Fatalf("unexpected combined kinds: ok=%v kinds=%v", ok, kinds)
	}
	if _, ok := desktopAccountKinds("unknown"); ok {
		t.Fatal("unknown kind must be rejected")
	}
}

func TestDesktopAccountViewPermissions(t *testing.T) {
	h := &DesktopLoginHandler{}
	now := time.Now().UTC()
	account := &platformaccount.Account{ID: 7, TenantID: 1, PlatformCode: "doubao", AccountName: "豆包",
		CookiesCipher: "encrypted", Status: platformaccount.StatusHealthy, CreatedBy: 20,
		CredentialVersion: 3, LastCheckAt: &now, CreatedAt: now}
	member := middleware.DesktopActor{TenantID: 1, UserID: 10, Role: desktoplogin.RoleOrgUser}
	view := h.accountView(member, desktoplogin.KindMetric, account)
	if !view.CanCheck || !view.CanRename || view.CanOpen || view.CanRelogin || view.CanDelete {
		t.Fatalf("unexpected member peer permissions: %+v", view)
	}
	admin := middleware.DesktopActor{TenantID: 1, UserID: 10, Role: desktoplogin.RoleOrgAdmin}
	view = h.accountView(admin, desktoplogin.KindMetric, account)
	if !view.CanOpen || !view.CanCheck || !view.CanRelogin || !view.CanRename || !view.CanDelete {
		t.Fatalf("unexpected admin permissions: %+v", view)
	}
}

func TestDesktopAccountViewAllowsPublicOpenForNewClient(t *testing.T) {
	h := &DesktopLoginHandler{}
	now := time.Now().UTC()
	account := &platformaccount.Account{ID: 8, TenantID: 0, PlatformCode: "doubao", AccountName: "共享豆包",
		IsPublicPool: 1, CookiesCipher: "encrypted", Status: platformaccount.StatusExpired,
		CredentialVersion: 4, LastCheckAt: &now, CreatedAt: now}
	member := middleware.DesktopActor{TenantID: 1, UserID: 10, Role: desktoplogin.RoleOrgUser, ClientVersion: "0.1.15"}
	view := h.accountView(member, desktoplogin.KindMetric, account)
	if !view.CanOpen || !view.IsPublicPool || view.CanRelogin || view.CanRename || view.CanDelete {
		t.Fatalf("unexpected public account permissions: %+v", view)
	}
	member.ClientVersion = "0.1.14"
	if old := h.accountView(member, desktoplogin.KindMetric, account); old.CanOpen {
		t.Fatalf("legacy client unexpectedly opened public account: %+v", old)
	}
}

func TestDesktopManifestIncludesHomeURL(t *testing.T) {
	h := &DesktopLoginHandler{}
	manifest := h.makeManifest(desktoplogin.KindMetric, "doubao", "豆包",
		"https://www.doubao.com/login", "https://www.doubao.com/chat", "rule")
	if manifest.HomeURL != "https://www.doubao.com/chat" {
		t.Fatalf("home_url=%q", manifest.HomeURL)
	}
	if manifest.Compatibility == "disabled" {
		t.Fatal("desktop platform must be available without a server-side enable switch")
	}
}

func TestDesktopTaojianghuManifestIncludesNarrowFirstPartyLoginOrigins(t *testing.T) {
	h := &DesktopLoginHandler{}
	manifest := h.makeManifest(desktoplogin.KindSelfMedia, "taojianghu", "淘江湖",
		"https://jianghu.taobao.com/", "https://jianghu.taobao.com/topicId/122601", "rule")
	want := map[string]bool{
		"https://jianghu.taobao.com":  false,
		"https://login.taobao.com":    false,
		"https://passport.taobao.com": false,
		"https://m.taobao.com":        false,
	}
	for _, origin := range manifest.AllowedOrigins {
		if _, ok := want[origin]; ok {
			want[origin] = true
		}
		if origin == "https://taobao.com" {
			t.Fatal("manifest must not route every taobao.com subdomain")
		}
	}
	for origin, found := range want {
		if !found {
			t.Fatalf("missing allowed origin %q: %v", origin, manifest.AllowedOrigins)
		}
	}
}

func TestDesktopManualConfirmationAuditNoteIsStable(t *testing.T) {
	if desktopManualConfirmationNote != "用户人工确认，本机验活后需确认第三方主体" {
		t.Fatalf("unexpected manual confirmation audit note: %q", desktopManualConfirmationNote)
	}
}

func TestBaijiaReloginRequiresPostLoginAuthorConfirmation(t *testing.T) {
	for _, tc := range []struct {
		kind, platform, mode string
		want                 bool
	}{
		{desktoplogin.KindSelfMedia, "baijiahao", desktoplogin.ModeRelogin, true},
		{desktoplogin.KindSelfMedia, "baijiahao", desktoplogin.ModeOpen, true},
		{desktoplogin.KindSelfMedia, "baijiahao", desktoplogin.ModeCreate, false},
		{desktoplogin.KindSelfMedia, "sohu", desktoplogin.ModeRelogin, false},
		{desktoplogin.KindMetric, "baijiahao", desktoplogin.ModeRelogin, false},
	} {
		if got := desktopBaijiaReloginNeedsConfirmation(tc.kind, tc.platform, tc.mode); got != tc.want {
			t.Errorf("confirmation kind=%s platform=%s mode=%s got=%t want=%t",
				tc.kind, tc.platform, tc.mode, got, tc.want)
		}
	}
}

type desktopValidationFallbackSpy struct {
	required bool
	failed   bool
	status   string
	code     string
	message  string
}

func (s *desktopValidationFallbackSpy) RequireConfirmation(_ context.Context, _, _, code, message string) error {
	s.required = true
	s.code = code
	s.message = message
	return nil
}

func (s *desktopValidationFallbackSpy) CompleteWithError(_ context.Context, _, _, status, code, message string) error {
	s.failed = true
	s.status = status
	s.code = code
	s.message = message
	return nil
}

func TestValidationFailurePreservesCandidateOnlyForConfirmationClients(t *testing.T) {
	modern := &desktopValidationFallbackSpy{}
	if err := recordDesktopValidationFallback(context.Background(), modern, true, "session", "worker",
		"cloud_validation_failed", "云端未确认登录态可用，可人工确认保存"); err != nil {
		t.Fatal(err)
	}
	if !modern.required || modern.failed || modern.code != "cloud_validation_failed" {
		t.Fatalf("confirmation client fallback=%+v", modern)
	}

	legacy := &desktopValidationFallbackSpy{}
	if err := recordDesktopValidationFallback(context.Background(), legacy, false, "session", "worker",
		"cloud_validation_failed", "must not reach legacy client"); err != nil {
		t.Fatal(err)
	}
	if legacy.required || !legacy.failed || legacy.status != desktoplogin.StatusActionRequired ||
		legacy.code != "cloud_validation_failed" || legacy.message != "本机验活证据不足，原登录态未变更" {
		t.Fatalf("legacy client fallback=%+v", legacy)
	}
}

func TestDesktopMetricLoginRuleContainsOnlyReadOnlyDetectionFields(t *testing.T) {
	raw := desktopMetricLoginRule(&metricrule.Rule{
		PlatformCode: "doubao", PlatformName: "豆包",
		HomeURL: "https://www.doubao.com/chat", LoginURL: "https://www.doubao.com/chat",
		LoggedInSelectors: json.RawMessage(`["textarea"]`),
		LoginCheck:        json.RawMessage(`{"all_of":[{"kind":"no_text","texts":["登录"]}]}`),
		InputSelectors:    json.RawMessage(`["textarea"]`),
		SendSelectors:     json.RawMessage(`["button.send"]`),
	})
	var got map[string]any
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if got["platform_code"] != "doubao" || got["login_check"] == nil || got["login_composer_selectors"] == nil {
		t.Fatalf("missing login detection fields: %v", got)
	}
	for _, forbidden := range []string{"input_selectors", "send_selectors", "probe_question", "prepare_steps"} {
		if _, ok := got[forbidden]; ok {
			t.Fatalf("unsafe metric field %q leaked to desktop rule: %v", forbidden, got)
		}
	}
}

func TestDesktopSelfMediaLoginRulesCoverCookieUnstablePlatforms(t *testing.T) {
	for _, code := range []string{"sohu", "netease", "eastmoney", "topnews", "yidian", "tonghuashun"} {
		raw := desktopSelfMediaLoginRule(code, code, "https://example.com/login", "https://example.com/home")
		if len(raw) == 0 {
			t.Fatalf("%s has no automatic login detector", code)
		}
		var got map[string]any
		if err := json.Unmarshal(raw, &got); err != nil || got["login_check"] == nil {
			t.Fatalf("%s detector invalid: %s err=%v", code, raw, err)
		}
		if code == "tonghuashun" {
			check, _ := got["login_check"].(map[string]any)
			script, _ := check["js"].(string)
			for _, marker := range []string{"upass.10jqka.com.cn", "t.10jqka.com.cn", "/login", ".login-dialog", ".creator-nav", ".user-info"} {
				if !strings.Contains(script, marker) {
					t.Errorf("同花顺登录判定缺少 %s", marker)
				}
			}
		}
	}
	if raw := desktopSelfMediaLoginRule("unknown", "unknown", "https://example.com/login", "https://example.com/home"); len(raw) != 0 {
		t.Fatalf("unknown platform received guessed detector: %s", raw)
	}
}

func TestDesktopQiehaoWaitsForCompleteTencentCredential(t *testing.T) {
	h := &DesktopLoginHandler{}
	items, err := h.manifests(context.Background(), 0, desktoplogin.KindSelfMedia)
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range items {
		if item.PlatformCode != "qiehao" {
			continue
		}
		groups := make(map[string]bool, len(item.AuthCookieGroups))
		for _, group := range item.AuthCookieGroups {
			if len(group) == 1 {
				groups[group[0]] = true
			}
		}
		if !groups["srcaccessToken"] || !groups["userid"] {
			t.Fatalf("qiehao credential groups are incomplete: %v", item.AuthCookieGroups)
		}
		return
	}
	t.Fatal("qiehao manifest missing")
}

func TestDesktopCommitFailureDoesNotMislabelEveryErrorAsConflict(t *testing.T) {
	status, code, message := desktopCommitFailure(selfmedia.ErrAccountPublishing)
	if status != desktoplogin.StatusActionRequired || code != "account_busy" || !strings.Contains(message, "运行中的任务") {
		t.Fatalf("busy mapping = %q %q %q", status, code, message)
	}
	status, code, message = desktopCommitFailure(desktoplogin.ErrCredentialConflict)
	if status != desktoplogin.StatusFailed || code != "credential_conflict" || !strings.Contains(message, "其他登录更新") {
		t.Fatalf("conflict mapping = %q %q %q", status, code, message)
	}
	status, code, message = desktopCommitFailure(errors.New("database unavailable"))
	if status != desktoplogin.StatusFailed || code != "credential_commit_failed" || strings.Contains(message, "冲突") {
		t.Fatalf("generic mapping = %q %q %q", status, code, message)
	}
	status, code, message = desktopCommitFailure(desktoplogin.ErrAccountManaged)
	if status != desktoplogin.StatusFailed || code != "platform_account_managed" || !strings.Contains(message, "平台统一维护") {
		t.Fatalf("managed mapping = %q %q %q", status, code, message)
	}
}

func TestDesktopCommitDispositionRetainsOnlyRetryableFailuresForNewClients(t *testing.T) {
	retryable := []struct {
		name string
		err  error
		code string
	}{
		{"account busy", desktoplogin.ErrAccountBusy, "account_busy"},
		{"database deadlock", errors.New("deadlock found when trying to get lock"), "credential_save_retryable"},
		{"database timeout", context.DeadlineExceeded, "credential_save_retryable"},
	}
	for _, tt := range retryable {
		t.Run(tt.name, func(t *testing.T) {
			confirm, status, code, message := desktopCommitDisposition(tt.err, true)
			if !confirm || status != desktoplogin.StatusConfirmationRequired || code != tt.code || !strings.Contains(message, "本机验活已通过") {
				t.Fatalf("disposition = confirm:%v status:%q code:%q message:%q", confirm, status, code, message)
			}
		})
	}
	for _, err := range []error{
		desktoplogin.ErrCredentialConflict,
		desktoplogin.ErrPlatformSubject,
		desktoplogin.ErrCandidateInvalid,
		desktoplogin.ErrInvalidTransition,
		desktoplogin.ErrForbidden,
		gorm.ErrRecordNotFound,
	} {
		if confirm, _, _, _ := desktopCommitDisposition(err, true); confirm {
			t.Fatalf("terminal error %v retained candidate", err)
		}
	}
	if confirm, status, _, _ := desktopCommitDisposition(errors.New("database unavailable"), false); confirm || status != desktoplogin.StatusFailed {
		t.Fatalf("legacy client changed behavior: confirm=%v status=%q", confirm, status)
	}
}
