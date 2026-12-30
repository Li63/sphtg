package handlers

import (
	"bufio"
	"context"
	"crypto/ed25519"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"go.uber.org/zap"
	xnetproxy "golang.org/x/net/proxy"
	"gorm.io/gorm"

	"github.com/yuanxujie/geo-system/internal/app/middleware"
	"github.com/yuanxujie/geo-system/internal/domain/auth"
	"github.com/yuanxujie/geo-system/internal/domain/branding"
	"github.com/yuanxujie/geo-system/internal/domain/desktoplogin"
	"github.com/yuanxujie/geo-system/internal/domain/metric"
	metricrule "github.com/yuanxujie/geo-system/internal/domain/metric/rule"
	"github.com/yuanxujie/geo-system/internal/domain/platformaccount"
	domainproxy "github.com/yuanxujie/geo-system/internal/domain/proxy"
	"github.com/yuanxujie/geo-system/internal/domain/selfmedia"
	"github.com/yuanxujie/geo-system/internal/domain/systemsettings"
	"github.com/yuanxujie/geo-system/internal/domain/tenant"
	"github.com/yuanxujie/geo-system/internal/domain/user"
	"github.com/yuanxujie/geo-system/internal/pkg/jwt"
)

// DesktopLoginHandler exposes the narrow, device-signed desktop
// credential-handoff API. Stored credentials are returned only to a native
// open/check session, and credential commits rely exclusively on signed local
// Chrome validation evidence.
type DesktopLoginHandler struct {
	Auth       *auth.Service
	Desktop    *desktoplogin.Service
	Users      *user.Service
	Tenants    *tenant.Service
	Branding   *branding.Service
	Settings   *systemsettings.Service
	AccountSvc *platformaccount.Service
	Rules      *metricrule.Service
	Selfmedia  *selfmedia.Service
	Metric     *metric.Service
	Proxy      *domainproxy.Service
	Nonces     desktoplogin.NonceStore
	Log        *zap.Logger
}

const desktopManualConfirmationNote = "用户人工确认，本机验活后需确认第三方主体"

func (h *DesktopLoginHandler) Login(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	var req desktoplogin.LoginRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		desktopError(c, http.StatusBadRequest, "invalid_request", "登录信息格式不正确")
		return
	}
	publicKey, err := decodeDesktopPublicKey(req.DevicePublicKey)
	if err != nil {
		desktopError(c, http.StatusBadRequest, "invalid_device_key", "设备公钥无效")
		return
	}
	authenticated, code, err := h.Auth.Authenticate(auth.LoginInput{
		Channel: "portal", Email: req.Email, Password: req.Password, IP: c.ClientIP(),
		EnforceEntrance: h.Settings != nil && h.Settings.Bool(systemsettings.CatSecurity, systemsettings.KeyPortalEntranceIsolation),
		EntranceAgentID: h.entranceAgentID(c),
	})
	if err != nil {
		status := http.StatusUnauthorized
		if code == auth.ErrCodeUserDisabled || code == auth.ErrCodeOrgDisabled || code == auth.ErrCodeOrgExpired || code == auth.ErrCodeWrongEntrance {
			status = http.StatusForbidden
		}
		desktopError(c, status, code, err.Error())
		return
	}
	if h.Tenants == nil {
		desktopError(c, http.StatusServiceUnavailable, "desktop_auth_unavailable", "桌面认证服务未就绪")
		return
	}
	if !desktoplogin.CanRegisterDevice(authenticated.User.Role) {
		desktopError(c, http.StatusForbidden, "role_mismatch", "当前账号不是企业用户")
		return
	}
	organization, tenantErr := h.Tenants.Get(authenticated.User.TenantID)
	if tenantErr != nil || organization == nil || organization.Status != 1 || organization.OrgType != "enterprise" || organization.Expired() {
		desktopError(c, http.StatusForbidden, "tenant_unavailable", "企业已停用或服务已到期")
		return
	}
	device, pair, err := h.Desktop.RegisterDevice(c.Request.Context(), desktoplogin.RegisterDeviceInput{
		TenantID: authenticated.User.TenantID, UserID: authenticated.User.ID,
		UserSessionVersion: authenticated.SessionVersion, Name: req.DeviceName, OS: req.OS,
		ClientVersion: req.ClientVersion, PublicKey: publicKey, Role: authenticated.User.Role,
	})
	if err != nil {
		desktopError(c, http.StatusBadRequest, "device_registration_failed", "设备注册失败")
		return
	}
	c.JSON(http.StatusOK, desktoplogin.LoginResponse{TokenPair: pair, DeviceID: device.ID,
		User: desktoplogin.UserView{ID: authenticated.User.ID, TenantID: authenticated.User.TenantID,
			Email: authenticated.User.Email, Role: authenticated.User.Role, DisplayName: authenticated.User.DisplayName}})
}

// Refresh is not access-token protected, but still requires proof of possession
// of the registered device private key and rotates the refresh token once.
func (h *DesktopLoginHandler) Refresh(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	body, err := io.ReadAll(io.LimitReader(c.Request.Body, 64<<10))
	if err != nil || len(body) == 0 || len(body) >= 64<<10 {
		desktopError(c, http.StatusBadRequest, "invalid_request", "刷新请求无效")
		return
	}
	var req desktoplogin.RefreshRequest
	if err := json.Unmarshal(body, &req); err != nil || req.DeviceID == "" || req.RefreshToken == "" {
		desktopError(c, http.StatusBadRequest, "invalid_request", "刷新请求无效")
		return
	}
	device, err := h.Desktop.GetDevice(c.Request.Context(), req.DeviceID)
	if err != nil || device.RevokedAt != nil || c.GetHeader("X-Geo-Device-Id") != req.DeviceID {
		desktopError(c, http.StatusUnauthorized, "invalid_device_token", "设备登录已失效")
		return
	}
	current, err := h.Users.Get(device.UserID)
	if err != nil || current.Status != 1 || current.TenantID != device.TenantID || current.SessionVersion != device.UserSessionVersion ||
		(jwt.Role(current.Role) != jwt.RoleOrgAdmin && jwt.Role(current.Role) != jwt.RoleOrgUser) {
		desktopError(c, http.StatusUnauthorized, "user_session_changed", "企业账号状态已变更，请重新登录")
		return
	}
	organization, tenantErr := h.Tenants.Get(device.TenantID)
	if tenantErr != nil || organization.Status != 1 || organization.OrgType != "enterprise" || organization.Expired() {
		desktopError(c, http.StatusForbidden, "tenant_unavailable", "企业已停用或服务已到期")
		return
	}
	timestamp, err := strconv.ParseInt(strings.TrimSpace(c.GetHeader("X-Geo-Timestamp")), 10, 64)
	if err != nil {
		desktopError(c, http.StatusUnauthorized, "invalid_request_proof", "设备请求签名无效")
		return
	}
	proof := desktoplogin.RequestProof{Method: c.Request.Method, RequestURI: c.Request.URL.RequestURI(), Body: body,
		Timestamp: timestamp, Nonce: c.GetHeader("X-Geo-Nonce"), Signature: c.GetHeader("X-Geo-Signature")}
	if err := desktoplogin.VerifyRequest(c.Request.Context(), device.PublicKey, device.ID, proof, time.Now(), h.Nonces); err != nil {
		desktopError(c, http.StatusUnauthorized, "invalid_request_proof", "设备请求签名无效或已重放")
		return
	}
	pair, err := h.Desktop.RotateTokens(c.Request.Context(), device.ID, req.RefreshToken, current.Role, current.SessionVersion)
	if err != nil {
		desktopError(c, http.StatusUnauthorized, "invalid_refresh_token", "设备登录已失效，请重新登录")
		return
	}
	c.JSON(http.StatusOK, gin.H{"device_id": device.ID, "access_token": pair.AccessToken,
		"access_expires_at": pair.AccessExpiresAt, "refresh_token": pair.RefreshToken,
		"refresh_expires_at": pair.RefreshExpiresAt,
		"user": desktoplogin.UserView{ID: current.ID, TenantID: current.TenantID, Email: current.Email,
			Role: current.Role, DisplayName: current.DisplayName}})
}

func (h *DesktopLoginHandler) Platforms(c *gin.Context) {
	actor := middleware.MustDesktopActor(c)
	kind := strings.TrimSpace(c.Query("kind"))
	manifests, err := h.manifests(c.Request.Context(), actor.TenantID, kind)
	if err != nil {
		desktopError(c, http.StatusInternalServerError, "platform_list_failed", "读取平台清单失败")
		return
	}
	if !desktopSupportsConfirmation(actor.ClientVersion) {
		filtered := make([]desktoplogin.PlatformManifest, 0, len(manifests))
		for _, manifest := range manifests {
			if manifest.CanCreate {
				filtered = append(filtered, manifest)
			}
		}
		manifests = filtered
	}
	c.JSON(http.StatusOK, gin.H{"items": manifests})
}

func (h *DesktopLoginHandler) Accounts(c *gin.Context) {
	actor := middleware.MustDesktopActor(c)
	kind := strings.TrimSpace(c.Query("kind"))
	kinds, ok := desktopAccountKinds(kind)
	if !ok {
		desktopError(c, http.StatusBadRequest, "invalid_kind", "kind 必须为空、selfmedia 或 metric")
		return
	}

	items := make([]desktoplogin.AccountView, 0)
	seen := make(map[int64]struct{})
	for _, accountKind := range kinds {
		if accountKind == desktoplogin.KindMetric {
			if h.Metric == nil {
				desktopError(c, http.StatusServiceUnavailable, "metric_unavailable", "AI 测评账号服务不可用")
				return
			}
			managed, managedErr := h.Metric.MetricAccountManaged(actor.TenantID)
			if managedErr != nil {
				desktopError(c, http.StatusServiceUnavailable, "metric_account_source_unavailable", "读取 AI 测评账号来源失败")
				return
			}
			if managed {
				continue
			}
		}
		codes, err := h.platformCodes(c.Request.Context(), accountKind)
		if err != nil {
			desktopError(c, http.StatusInternalServerError, "account_list_failed", "读取账号失败")
			return
		}
		for page := 1; ; page++ {
			list := h.AccountSvc.List
			if accountKind == desktoplogin.KindSelfMedia && desktopSupportsConfirmation(actor.ClientVersion) {
				list = h.AccountSvc.ListAvailableForTenant
			}
			rows, total, err := list(platformaccount.ListOpts{TenantID: actor.TenantID,
				PlatformCodes: codes, Page: page, PageSize: 200})
			if err != nil {
				desktopError(c, http.StatusInternalServerError, "account_list_failed", "读取账号失败")
				return
			}
			for _, account := range rows {
				if _, exists := seen[account.ID]; exists {
					continue
				}
				seen[account.ID] = struct{}{}
				items = append(items, h.accountView(actor, accountKind, &account))
			}
			if int64(page*200) >= total || len(rows) == 0 {
				break
			}
		}
	}
	c.JSON(http.StatusOK, gin.H{"items": items})
}

func (h *DesktopLoginHandler) accountView(actor middleware.DesktopActor, kind string, account *platformaccount.Account) desktoplogin.AccountView {
	if account == nil {
		return desktoplogin.AccountView{}
	}
	public := account.IsPublicPool == 1
	canManage := desktoplogin.CanManageAccount(actor.Role, actor.TenantID, actor.UserID, account.TenantID, public)
	baseCredentialPermission := desktoplogin.CanReloginAccount(actor.Role, actor.TenantID, actor.UserID,
		account.TenantID, account.CreatedBy, public)
	canOpen := desktoplogin.CanOpenAccount(actor.Role, actor.TenantID, actor.UserID,
		account.TenantID, account.CreatedBy, public)
	if public && !desktopSupportsConfirmation(actor.ClientVersion) {
		canOpen = false
	}
	isAdmin := jwt.Role(actor.Role) == jwt.RoleOrgAdmin
	hasCredential := strings.TrimSpace(account.CookiesCipher) != ""
	disabledReason := ""
	switch {
	case !canOpen:
		disabledReason = "仅账号创建者或企业管理员可打开平台"
	case !hasCredential:
		disabledReason = "账号尚无可用登录态"
	}
	return desktoplogin.AccountView{
		ID: account.ID, Kind: kind, PlatformCode: account.PlatformCode, AccountName: account.AccountName,
		Status: account.Status, LastCheckAt: account.LastCheckAt, CreatedAt: account.CreatedAt,
		CreatedBy: account.CreatedBy, CredentialVersion: account.CredentialVersion,
		IsPublicPool: public, CanOpen: canOpen && hasCredential, CanCheck: canManage,
		CanRelogin: baseCredentialPermission && (account.PlatformSubjectHash != "" || isAdmin),
		CanRename:  canManage, CanDelete: desktoplogin.CanDeleteAccount(actor.Role, actor.TenantID, actor.UserID, account.TenantID, public),
		DisabledReason:              disabledReason,
		RequiresSubjectConfirmation: baseCredentialPermission && account.PlatformSubjectHash == "" && isAdmin,
	}
}

type desktopAccountOperationRequest struct {
	Kind        string `json:"kind"`
	AccountName string `json:"account_name,omitempty"`
}

func (h *DesktopLoginHandler) accountForOperation(ctx context.Context, tenantID, accountID int64, kind string) (*platformaccount.Account, desktoplogin.PlatformManifest, error) {
	if kind != desktoplogin.KindSelfMedia && kind != desktoplogin.KindMetric {
		return nil, desktoplogin.PlatformManifest{}, desktoplogin.ErrPlatformMismatch
	}
	var account *platformaccount.Account
	var err error
	if kind == desktoplogin.KindMetric {
		if h.Metric == nil {
			return nil, desktoplogin.PlatformManifest{}, errors.New("metric service unavailable")
		}
		managed, managedErr := h.Metric.MetricAccountManaged(tenantID)
		if managedErr != nil {
			return nil, desktoplogin.PlatformManifest{}, managedErr
		}
		if managed {
			return nil, desktoplogin.PlatformManifest{}, metric.ErrPlatformAccountManaged
		}
		account, err = h.AccountSvc.Get(tenantID, accountID)
		if err == nil && account.IsPublicPool != 0 {
			err = gorm.ErrRecordNotFound
		}
	} else {
		account, err = h.AccountSvc.GetForPublish(tenantID, accountID)
	}
	if err != nil {
		return nil, desktoplogin.PlatformManifest{}, desktoplogin.ErrNotFound
	}
	manifest, ok, err := h.manifest(ctx, tenantID, kind, account.PlatformCode)
	if err != nil {
		return nil, desktoplogin.PlatformManifest{}, err
	}
	if !ok {
		return nil, desktoplogin.PlatformManifest{}, desktoplogin.ErrPlatformMismatch
	}
	return account, manifest, nil
}

func (h *DesktopLoginHandler) rejectManagedMetric(c *gin.Context, tenantID int64, kind string) bool {
	if kind != desktoplogin.KindMetric {
		return false
	}
	if h.Metric == nil {
		desktopError(c, http.StatusServiceUnavailable, "metric_unavailable", "AI 测评账号服务不可用")
		return true
	}
	managed, err := h.Metric.MetricAccountManaged(tenantID)
	if err != nil {
		desktopError(c, http.StatusServiceUnavailable, "metric_account_source_unavailable", "读取 AI 测评账号来源失败")
		return true
	}
	if !managed {
		return false
	}
	desktopError(c, http.StatusForbidden, "platform_account_managed", "AI 测评账号由平台统一维护，企业端不可操作")
	return true
}

func (h *DesktopLoginHandler) rejectManagedDesktopSession(c *gin.Context, actor middleware.DesktopActor, sessionID string) bool {
	kind, err := h.Desktop.OwnedSessionKind(c.Request.Context(), actor.TenantID, actor.UserID, actor.DeviceID, sessionID)
	if err != nil {
		h.sessionError(c, err)
		return true
	}
	return h.rejectManagedMetric(c, actor.TenantID, kind)
}

func (h *DesktopLoginHandler) accountBrowserBusy(ctx context.Context, kind string, tenantID, accountID int64) (bool, error) {
	busy, err := h.Desktop.AccountHasActiveSession(ctx, tenantID, accountID)
	if err != nil || busy {
		return busy, err
	}
	switch kind {
	case desktoplogin.KindSelfMedia:
		return h.Selfmedia != nil && h.Selfmedia.ActiveManualBrowserSession(tenantID, accountID) != nil, nil
	case desktoplogin.KindMetric:
		return h.Metric != nil && h.Metric.ActiveManualBrowserSession(ctx, tenantID, accountID) != nil, nil
	default:
		return false, desktoplogin.ErrPlatformMismatch
	}
}

func (h *DesktopLoginHandler) CheckAccount(c *gin.Context) {
	// Legacy clients asked the server to browse the third-party site. That path
	// is intentionally disabled: account checks now require a short-lived local
	// Chrome session and device-signed completion evidence.
	desktopError(c, http.StatusUpgradeRequired, "client_upgrade_required", "请升级到 0.2.101 或更高版本，使用本机 Chrome 检测账号")
}

func (h *DesktopLoginHandler) RenameAccount(c *gin.Context) {
	actor := middleware.MustDesktopActor(c)
	id, ok := parsePositiveID(c, "id")
	if !ok {
		return
	}
	var req desktopAccountOperationRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		desktopError(c, http.StatusBadRequest, "invalid_request", "账号名称参数无效")
		return
	}
	if h.rejectManagedMetric(c, actor.TenantID, req.Kind) {
		return
	}
	name := desktopAccountName(req.AccountName)
	if name == "" {
		desktopError(c, http.StatusBadRequest, "invalid_account_name", "账号名称不能为空")
		return
	}
	account, _, err := h.accountForOperation(c.Request.Context(), actor.TenantID, id, req.Kind)
	if err != nil {
		h.accountError(c, err)
		return
	}
	if !desktoplogin.CanManageAccount(actor.Role, actor.TenantID, actor.UserID, account.TenantID, account.IsPublicPool == 1) {
		desktopError(c, http.StatusForbidden, "forbidden", "无权重命名该账号")
		return
	}
	if req.Kind == desktoplogin.KindSelfMedia {
		err = h.Selfmedia.RenameAccount(actor.TenantID, id, name)
	} else {
		err = h.Metric.RenameAccount(c.Request.Context(), actor.TenantID, id, name)
	}
	if err != nil {
		h.accountError(c, err)
		return
	}
	account, err = h.AccountSvc.Get(actor.TenantID, id)
	if err != nil {
		h.accountError(c, err)
		return
	}
	c.JSON(http.StatusOK, h.accountView(actor, req.Kind, account))
}

func (h *DesktopLoginHandler) DeleteAccount(c *gin.Context) {
	actor := middleware.MustDesktopActor(c)
	id, ok := parsePositiveID(c, "id")
	if !ok {
		return
	}
	kind := strings.TrimSpace(c.Query("kind"))
	if h.rejectManagedMetric(c, actor.TenantID, kind) {
		return
	}
	account, _, err := h.accountForOperation(c.Request.Context(), actor.TenantID, id, kind)
	if err != nil {
		h.accountError(c, err)
		return
	}
	if !desktoplogin.CanDeleteAccount(actor.Role, actor.TenantID, actor.UserID, account.TenantID, account.IsPublicPool == 1) {
		desktopError(c, http.StatusForbidden, "forbidden", "仅企业管理员可删除账号")
		return
	}
	if err := h.Desktop.DeleteAccountIfIdle(c.Request.Context(), actor.TenantID, id, kind); err != nil {
		h.accountError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

func (h *DesktopLoginHandler) OpenAccountSession(c *gin.Context) {
	actor := middleware.MustDesktopActor(c)
	id, ok := parsePositiveID(c, "id")
	if !ok {
		return
	}
	var req desktoplogin.OpenSessionRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		desktopError(c, http.StatusBadRequest, "invalid_request", "打开平台参数无效")
		return
	}
	if h.rejectManagedMetric(c, actor.TenantID, req.Kind) {
		return
	}
	account, manifest, err := h.accountForOperation(c.Request.Context(), actor.TenantID, id, req.Kind)
	if err != nil {
		h.accountError(c, err)
		return
	}
	if !desktoplogin.CanOpenAccount(actor.Role, actor.TenantID, actor.UserID,
		account.TenantID, account.CreatedBy, account.IsPublicPool == 1) || strings.TrimSpace(account.CookiesCipher) == "" {
		desktopError(c, http.StatusForbidden, "forbidden", "无权打开该账号或账号尚无登录态")
		return
	}
	device, err := h.Desktop.GetDevice(c.Request.Context(), actor.DeviceID)
	if err != nil || compareDesktopVersion(device.ClientVersion, manifest.MinClientVersion) < 0 {
		desktopError(c, http.StatusUpgradeRequired, "client_upgrade_required", "请升级桌面客户端后重试")
		return
	}
	if account.IsPublicPool == 1 && !desktopSupportsConfirmation(device.ClientVersion) {
		desktopError(c, http.StatusUpgradeRequired, "client_upgrade_required", "公共账号打开需要升级到 0.1.15 或更高版本")
		return
	}
	lockedEgress, lockedProxyID, networkRoute, err := h.resolveDesktopSessionRoute(
		actor.TenantID, req.Kind, account.PlatformCode, account.ID)
	if err != nil {
		h.sessionError(c, err)
		return
	}
	created, isNew, err := h.Desktop.CreateSession(c.Request.Context(), desktoplogin.CreateSessionInput{
		TenantID: actor.TenantID, UserID: actor.UserID, Role: actor.Role, DeviceID: actor.DeviceID,
		Request: desktoplogin.CreateSessionRequest{ClientRequestID: req.ClientRequestID, Kind: req.Kind,
			PlatformCode: account.PlatformCode, Mode: desktoplogin.ModeOpen, TargetAccountID: id},
		Manifest: manifest, TTL: desktoplogin.DefaultOpenTTL,
		LockedEgress: lockedEgress, LockedProxyID: lockedProxyID,
		ConfirmationSupported: desktopSupportsConfirmation(device.ClientVersion),
	})
	if err != nil {
		h.sessionError(c, err)
		return
	}
	bundle, err := h.Desktop.OpenBundle(c.Request.Context(), actor.TenantID, actor.UserID, actor.DeviceID, created.ID)
	if err != nil {
		if created.Status == desktoplogin.StatusWaitingCredentials {
			_ = h.Desktop.Cancel(c.Request.Context(), actor.TenantID, actor.UserID, actor.DeviceID, created.ID)
		}
		h.sessionError(c, err)
		return
	}
	status := http.StatusOK
	if isNew {
		status = http.StatusCreated
	}
	created.NetworkRoute = networkRoute
	c.JSON(status, desktoplogin.OpenSessionResponse{CreateSessionResponse: *created, Bundle: *bundle})
}

// CreateAccountCheckSession returns the current credential bundle only to the
// signed native client so it can perform a read-only check in local Chrome.
func (h *DesktopLoginHandler) CreateAccountCheckSession(c *gin.Context) {
	actor := middleware.MustDesktopActor(c)
	id, ok := parsePositiveID(c, "id")
	if !ok {
		return
	}
	var req desktoplogin.OpenSessionRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		desktopError(c, http.StatusBadRequest, "invalid_request", "账号检测参数无效")
		return
	}
	if h.rejectManagedMetric(c, actor.TenantID, req.Kind) {
		return
	}
	account, manifest, err := h.accountForOperation(c.Request.Context(), actor.TenantID, id, req.Kind)
	if err != nil {
		h.accountError(c, err)
		return
	}
	if !desktoplogin.CanManageAccount(actor.Role, actor.TenantID, actor.UserID,
		account.TenantID, account.IsPublicPool == 1) || strings.TrimSpace(account.CookiesCipher) == "" {
		desktopError(c, http.StatusForbidden, "forbidden", "无权检测该账号或账号尚无登录态")
		return
	}
	device, err := h.Desktop.GetDevice(c.Request.Context(), actor.DeviceID)
	if err != nil || compareDesktopVersion(device.ClientVersion, desktoplogin.DefaultMinimumClient) < 0 ||
		compareDesktopVersion(device.ClientVersion, manifest.MinClientVersion) < 0 {
		desktopError(c, http.StatusUpgradeRequired, "client_upgrade_required", "请升级到 0.2.101 或更高版本后重试")
		return
	}
	lockedEgress, lockedProxyID, networkRoute, err := h.resolveDesktopSessionRoute(
		actor.TenantID, req.Kind, account.PlatformCode, account.ID)
	if err != nil {
		h.sessionError(c, err)
		return
	}
	created, isNew, err := h.Desktop.CreateSession(c.Request.Context(), desktoplogin.CreateSessionInput{
		TenantID: actor.TenantID, UserID: actor.UserID, Role: actor.Role, DeviceID: actor.DeviceID,
		Request: desktoplogin.CreateSessionRequest{ClientRequestID: req.ClientRequestID, Kind: req.Kind,
			PlatformCode: account.PlatformCode, Mode: desktoplogin.ModeCheck, TargetAccountID: id},
		Manifest: manifest, TTL: desktoplogin.DefaultOpenTTL,
		LockedEgress: lockedEgress, LockedProxyID: lockedProxyID,
	})
	if err != nil {
		h.sessionError(c, err)
		return
	}
	bundle, err := h.Desktop.OpenBundle(c.Request.Context(), actor.TenantID, actor.UserID, actor.DeviceID, created.ID)
	if err != nil {
		if created.Status == desktoplogin.StatusWaitingCredentials {
			_ = h.Desktop.Cancel(c.Request.Context(), actor.TenantID, actor.UserID, actor.DeviceID, created.ID)
		}
		h.sessionError(c, err)
		return
	}
	status := http.StatusOK
	if isNew {
		status = http.StatusCreated
	}
	created.NetworkRoute = networkRoute
	c.Header("Cache-Control", "no-store")
	c.JSON(status, desktoplogin.OpenSessionResponse{CreateSessionResponse: *created, Bundle: *bundle})
}

func (h *DesktopLoginHandler) CompleteAccountCheckSession(c *gin.Context) {
	actor := middleware.MustDesktopActor(c)
	id, ok := parsePositiveID(c, "id")
	if !ok {
		return
	}
	var req desktoplogin.CompleteLocalCheckRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		desktopError(c, http.StatusBadRequest, "invalid_request", "本机账号检测结果无效")
		return
	}
	session, err := h.Desktop.CompleteLocalCheck(c.Request.Context(), desktoplogin.CompleteLocalCheckInput{
		TenantID: actor.TenantID, UserID: actor.UserID, DeviceID: actor.DeviceID,
		SessionID: c.Param("sessionID"), AccountID: id, Evidence: req,
	})
	if err != nil {
		h.sessionError(c, err)
		return
	}
	account, err := h.AccountSvc.Get(actor.TenantID, session.TargetAccountID)
	if err != nil {
		h.accountError(c, desktoplogin.ErrNotFound)
		return
	}
	c.JSON(http.StatusOK, h.accountView(actor, session.Kind, account))
}

// ToutiaoInternalPreSubmitPreflight is a signed native gate for one fixed local
// sample. Its domain check only reads publishing state; desktop authentication
// still consumes a nonce and updates the device's last-use timestamp.
// It never creates a publish task or acceptance attempt.
func (h *DesktopLoginHandler) ToutiaoInternalPreSubmitPreflight(c *gin.Context) {
	actor := middleware.MustDesktopActor(c)
	c.Header("Cache-Control", "no-store")
	id, ok := parsePositiveID(c, "id")
	if !ok {
		return
	}
	var req struct {
		SessionID    string `json:"session_id"`
		PlatformCode string `json:"platform_code"`
		SampleTitle  string `json:"sample_title"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		desktopError(c, http.StatusBadRequest, "invalid_request", "预填写核验参数无效")
		return
	}
	result := h.Desktop.ToutiaoPreSubmitPreflight(c.Request.Context(), desktoplogin.ToutiaoPreSubmitInput{
		TenantID: actor.TenantID, UserID: actor.UserID, Role: actor.Role, DeviceID: actor.DeviceID,
		AccountID: id, SessionID: req.SessionID, PlatformCode: req.PlatformCode, SampleTitle: req.SampleTitle,
	})
	c.JSON(http.StatusOK, result)
}

// DryRunPublishConfig is intentionally available only behind DesktopAuth's
// device signature. It returns publishing parameters to the native client for
// a user-owned account; the portal never receives sensitive values.
func (h *DesktopLoginHandler) DryRunPublishConfig(c *gin.Context) {
	actor := middleware.MustDesktopActor(c)
	c.Header("Cache-Control", "no-store")
	if !selfmedia.DesktopRevisionAtLeast(actor.ClientVersion, "0.2.17") {
		desktopError(c, http.StatusUpgradeRequired, "client_upgrade_required", "请升级桌面客户端后重试")
		return
	}
	id, ok := parsePositiveID(c, "id")
	if !ok {
		return
	}
	account, _, err := h.accountForOperation(c.Request.Context(), actor.TenantID, id, desktoplogin.KindSelfMedia)
	if err != nil {
		h.accountError(c, err)
		return
	}
	if !desktoplogin.CanOpenAccount(actor.Role, actor.TenantID, actor.UserID,
		account.TenantID, account.CreatedBy, account.IsPublicPool == 1) || strings.TrimSpace(account.CookiesCipher) == "" {
		desktopError(c, http.StatusForbidden, "forbidden", "无权读取该账号发布参数或账号尚无登录态")
		return
	}
	if h.Selfmedia == nil {
		desktopError(c, http.StatusServiceUnavailable, "selfmedia_unavailable", "发布参数服务未就绪")
		return
	}
	public, sensitive, err := h.Selfmedia.DesktopDryRunAccountConfig(account)
	if err != nil {
		desktopError(c, http.StatusConflict, "publish_config_unavailable", "账号发布参数暂时无法读取")
		return
	}
	c.JSON(http.StatusOK, gin.H{"account_id": id, "platform_code": account.PlatformCode,
		"account_name": account.AccountName, "login_name": account.LoginName,
		"credential_version":    account.CredentialVersion,
		"platform_subject_hash": account.PlatformSubjectHash,
		"extra_config":          public, "sensitive_config": sensitive})
}

func desktopAccountKinds(kind string) ([]string, bool) {
	switch strings.TrimSpace(kind) {
	case "":
		return []string{desktoplogin.KindSelfMedia, desktoplogin.KindMetric}, true
	case desktoplogin.KindSelfMedia:
		return []string{desktoplogin.KindSelfMedia}, true
	case desktoplogin.KindMetric:
		return []string{desktoplogin.KindMetric}, true
	default:
		return nil, false
	}
}

func (h *DesktopLoginHandler) CreateSession(c *gin.Context) {
	actor := middleware.MustDesktopActor(c)
	var req desktoplogin.CreateSessionRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		desktopError(c, http.StatusBadRequest, "invalid_request", "登录会话参数无效")
		return
	}
	if req.Mode == desktoplogin.ModeOpen {
		desktopError(c, http.StatusBadRequest, "invalid_request", "打开平台请使用账号打开接口")
		return
	}
	if h.rejectManagedMetric(c, actor.TenantID, req.Kind) {
		return
	}
	manifest, ok, err := h.manifest(c.Request.Context(), actor.TenantID, req.Kind, req.PlatformCode)
	if err != nil || !ok {
		desktopError(c, http.StatusNotFound, "platform_not_found", "平台不存在")
		return
	}
	if !manifest.CanCreate {
		desktopError(c, http.StatusForbidden, "platform_login_disabled", "该平台当前不允许新建或重新登录，但已有账号仍可打开")
		return
	}
	if req.Mode == desktoplogin.ModeRelogin {
		account, accountErr := h.AccountSvc.Get(actor.TenantID, req.TargetAccountID)
		if accountErr != nil || account.PlatformCode != req.PlatformCode {
			desktopError(c, http.StatusNotFound, "account_not_found", "目标账号不存在")
			return
		}
		if account.PlatformSubjectHash == "" && (jwt.Role(actor.Role) != jwt.RoleOrgAdmin || !req.ConfirmUnverifiableSubject) {
			desktopError(c, http.StatusForbidden, "platform_subject_unavailable", "该账号无法自动核对第三方身份；管理员可在明确确认风险后使用本机 Chrome 继续")
			return
		}
	}
	device, err := h.Desktop.GetDevice(c.Request.Context(), actor.DeviceID)
	if err != nil || compareDesktopVersion(device.ClientVersion, manifest.MinClientVersion) < 0 {
		desktopError(c, http.StatusUpgradeRequired, "client_upgrade_required", "请升级桌面客户端后重试")
		return
	}
	lockedEgress, lockedProxyID, networkRoute, err := h.resolveDesktopSessionRoute(
		actor.TenantID, req.Kind, req.PlatformCode, req.TargetAccountID)
	if err != nil {
		h.sessionError(c, err)
		return
	}
	response, created, err := h.Desktop.CreateSession(c.Request.Context(), desktoplogin.CreateSessionInput{
		TenantID: actor.TenantID, UserID: actor.UserID, Role: actor.Role, DeviceID: actor.DeviceID,
		Request: req, Manifest: manifest,
		LockedEgress: lockedEgress, LockedProxyID: lockedProxyID,
		ConfirmationSupported: desktopSupportsConfirmation(device.ClientVersion),
	})
	if err != nil {
		h.sessionError(c, err)
		return
	}
	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}
	response.NetworkRoute = networkRoute
	c.JSON(status, response)
}

func (h *DesktopLoginHandler) resolveDesktopSessionRoute(tenantID int64, kind, platformCode string, targetAccountID int64) (string, int64, desktoplogin.NetworkRoute, error) {
	if kind != desktoplogin.KindMetric && kind != desktoplogin.KindSelfMedia {
		return "", 0, desktoplogin.NetworkRoute{}, desktoplogin.ErrPlatformMismatch
	}
	return desktoplogin.EgressLocal, 0, desktoplogin.NetworkRoute{
		Mode: desktoplogin.EgressLocal, Status: "ready", RequiresTunnel: false,
	}, nil
}

func (h *DesktopLoginHandler) readyNetworkRoute(mode string, proxyID int64, allowLocalFallback bool) (string, int64, desktoplogin.NetworkRoute, error) {
	if mode == "direct" {
		return "direct", 0, desktoplogin.NetworkRoute{Mode: "direct", Status: "ready", RequiresTunnel: true, AllowLocalFallback: allowLocalFallback}, nil
	}
	if h.Proxy == nil {
		return "", 0, desktoplogin.NetworkRoute{}, desktoplogin.ErrProxyUnavailable
	}
	proxyURL, err := h.Proxy.ResolveURL(proxyID)
	if err != nil || !desktopProxyURLSupported(proxyURL) {
		return "", 0, desktoplogin.NetworkRoute{}, desktoplogin.ErrProxyUnavailable
	}
	location := ""
	if display := h.Proxy.DisplayByID(proxyID); display != nil {
		location = display.Location
	}
	return "proxy", proxyID, desktoplogin.NetworkRoute{Mode: "proxy", Status: "ready", Location: location, RequiresTunnel: true, AllowLocalFallback: allowLocalFallback}, nil
}

func (h *DesktopLoginHandler) UploadCredentials(c *gin.Context) {
	actor := middleware.MustDesktopActor(c)
	if h.rejectManagedDesktopSession(c, actor, c.Param("id")) {
		return
	}
	var req desktoplogin.UploadRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		desktopError(c, http.StatusBadRequest, "invalid_bundle", "候选登录态格式无效")
		return
	}
	status, err := h.Desktop.UploadCandidate(c.Request.Context(), desktoplogin.UploadCandidateInput{
		TenantID: actor.TenantID, UserID: actor.UserID, DeviceID: actor.DeviceID,
		SessionID: c.Param("id"), BundleJSON: req.Bundle, PlatformSubject: req.PlatformSubject,
		LocalValidation: req.LocalValidation,
	})
	if err != nil {
		h.sessionError(c, err)
		return
	}
	// Validation is detached from the request, but ClaimForValidation remains a
	// database CAS so duplicate uploads cannot start duplicate account swaps.
	go h.validateCandidate(c.Param("id"))
	c.JSON(http.StatusAccepted, status)
}

func (h *DesktopLoginHandler) IssueEgressToken(c *gin.Context) {
	actor := middleware.MustDesktopActor(c)
	if h.rejectManagedDesktopSession(c, actor, c.Param("id")) {
		return
	}
	response, err := h.Desktop.IssueEgressToken(c.Request.Context(), actor.TenantID, actor.UserID, actor.DeviceID, c.Param("id"))
	if err != nil {
		h.sessionError(c, err)
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusCreated, response)
}

var desktopEgressUpgrader = websocket.Upgrader{
	HandshakeTimeout: 10 * time.Second,
	ReadBufferSize:   16 * 1024, WriteBufferSize: 16 * 1024,
	CheckOrigin: func(r *http.Request) bool { return strings.TrimSpace(r.Header.Get("Origin")) == "" },
}

const (
	desktopEgressControlFrameLimit = 2 << 10
	desktopEgressDataFrameLimit    = 64 << 10
	desktopEgressSessionBudget     = int64(256 << 20)
	desktopEgressIdleTimeout       = 60 * time.Second
)

var desktopEgressConnections = struct {
	sync.Mutex
	sessions map[string]*desktopEgressUsage
}{sessions: make(map[string]*desktopEgressUsage)}

type desktopEgressUsage struct {
	connections int
	bytes       int64
	expiresAt   time.Time
}

func acquireDesktopEgressConnection(sessionID string, expiresAt time.Time) bool {
	desktopEgressConnections.Lock()
	defer desktopEgressConnections.Unlock()
	now := time.Now()
	for id, usage := range desktopEgressConnections.sessions {
		if usage.connections == 0 && !usage.expiresAt.After(now) {
			delete(desktopEgressConnections.sessions, id)
		}
	}
	usage := desktopEgressConnections.sessions[sessionID]
	if usage == nil {
		usage = &desktopEgressUsage{expiresAt: expiresAt}
		desktopEgressConnections.sessions[sessionID] = usage
	}
	if usage.connections >= 64 || usage.bytes >= desktopEgressSessionBudget || !usage.expiresAt.After(now) {
		return false
	}
	usage.connections++
	return true
}

func releaseDesktopEgressConnection(sessionID string) {
	desktopEgressConnections.Lock()
	defer desktopEgressConnections.Unlock()
	usage := desktopEgressConnections.sessions[sessionID]
	if usage == nil {
		return
	}
	if usage.connections > 0 {
		usage.connections--
	}
	if usage.connections == 0 && !usage.expiresAt.After(time.Now()) {
		delete(desktopEgressConnections.sessions, sessionID)
	}
}

func consumeDesktopEgressBudget(sessionID string, bytes int64) bool {
	if bytes < 0 {
		return false
	}
	desktopEgressConnections.Lock()
	defer desktopEgressConnections.Unlock()
	usage := desktopEgressConnections.sessions[sessionID]
	if usage == nil || usage.bytes > desktopEgressSessionBudget-bytes {
		return false
	}
	usage.bytes += bytes
	return true
}

func desktopEgressIODeadline(now, absolute time.Time) time.Time {
	idle := now.Add(desktopEgressIdleTimeout)
	if absolute.Before(idle) {
		return absolute
	}
	return idle
}

type desktopEgressTarget struct {
	Target string `json:"target"`
}

// EgressTunnel is authenticated by a single-use opaque ticket rather than the
// access token. One WebSocket transports one TCP connection.
func (h *DesktopLoginHandler) EgressTunnel(c *gin.Context) {
	token := strings.TrimSpace(c.GetHeader("X-Geo-Egress-Token"))
	session, err := h.Desktop.ConsumeEgressToken(c.Request.Context(), c.Param("id"), token)
	if err != nil {
		c.AbortWithStatus(http.StatusUnauthorized)
		return
	}
	if session.Kind == desktoplogin.KindMetric && h.Metric != nil {
		managed, managedErr := h.Metric.MetricAccountManaged(session.TenantID)
		if managedErr != nil || managed {
			c.AbortWithStatus(http.StatusForbidden)
			return
		}
	}
	if !acquireDesktopEgressConnection(session.ID, session.ExpiresAt) {
		c.AbortWithStatus(http.StatusTooManyRequests)
		return
	}
	defer releaseDesktopEgressConnection(session.ID)
	conn, err := desktopEgressUpgrader.Upgrade(c.Writer, c.Request, nil)
	if err != nil {
		return
	}
	defer conn.Close()
	conn.SetReadLimit(desktopEgressControlFrameLimit)
	_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	messageType, payload, err := conn.ReadMessage()
	if err != nil || messageType != websocket.TextMessage || len(payload) > 1024 {
		return
	}
	var request desktopEgressTarget
	if json.Unmarshal(payload, &request) != nil {
		return
	}
	host, port, err := desktoplogin.ValidateTunnelTarget(session, request.Target)
	if err != nil {
		return
	}
	// The 2 KiB limit protects the JSON control frame only. The desktop proxy
	// sends TCP payload in 32 KiB binary frames, so raise the limit before the
	// first TLS/HTTP frame or Gorilla will close valid traffic with code 1009.
	conn.SetReadLimit(desktopEgressDataFrameLimit)
	connectTarget, public := publicTunnelTarget(c.Request.Context(), host, port)
	if !public {
		return
	}
	var upstream net.Conn
	if session.LockedEgress == "proxy" {
		if h.Proxy == nil {
			return
		}
		proxyURL, resolveErr := h.Proxy.ResolveURL(session.LockedProxyID)
		if resolveErr != nil {
			return
		}
		upstream, err = dialProxyTunnel(c.Request.Context(), proxyURL, connectTarget)
	} else if session.LockedEgress == "direct" {
		dialer := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
		upstream, err = dialer.DialContext(c.Request.Context(), "tcp", connectTarget)
	} else {
		return
	}
	if err != nil {
		return
	}
	defer upstream.Close()
	_ = conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	if err := conn.WriteMessage(websocket.TextMessage, []byte(`{"ready":true}`)); err != nil {
		return
	}
	_ = conn.SetReadDeadline(time.Time{})
	deadline := session.ExpiresAt
	if max := time.Now().Add(30 * time.Minute); deadline.After(max) {
		deadline = max
	}
	_ = upstream.SetDeadline(deadline)
	watchDone := make(chan struct{})
	defer close(watchDone)
	go func() {
		ticker := time.NewTicker(2 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-watchDone:
				return
			case <-ticker.C:
				checkCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
				active := h.Desktop.EgressSessionActive(checkCtx, session.ID)
				cancel()
				if !active {
					_ = upstream.Close()
					_ = conn.Close()
					return
				}
			}
		}
	}()
	proxyDesktopEgress(session.ID, conn, upstream, deadline)
}

func publicTunnelTarget(ctx context.Context, host, port string) (string, bool) {
	lookupCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	addresses, err := net.DefaultResolver.LookupIPAddr(lookupCtx, host)
	if err != nil || len(addresses) == 0 {
		return "", false
	}
	selected := ""
	for _, address := range addresses {
		ip := address.IP
		addr, ok := netip.AddrFromSlice(ip)
		if !ok || !isPublicTunnelAddress(addr.Unmap()) {
			return "", false
		}
		if selected == "" {
			selected = net.JoinHostPort(ip.String(), port)
		}
	}
	return selected, selected != ""
}

func isPublicTunnelAddress(address netip.Addr) bool {
	if !address.IsValid() || !address.IsGlobalUnicast() || address.IsPrivate() ||
		address.IsLoopback() || address.IsLinkLocalUnicast() {
		return false
	}
	// Go's IsPrivate deliberately excludes several special-purpose ranges.
	// They are still unsuitable for a server-side CONNECT endpoint because
	// they can target non-public infrastructure or create DNS-rebinding gaps.
	blocked := []netip.Prefix{
		netip.MustParsePrefix("0.0.0.0/8"),
		netip.MustParsePrefix("100.64.0.0/10"),
		netip.MustParsePrefix("192.0.0.0/24"),
		netip.MustParsePrefix("192.0.2.0/24"),
		netip.MustParsePrefix("198.18.0.0/15"),
		netip.MustParsePrefix("198.51.100.0/24"),
		netip.MustParsePrefix("203.0.113.0/24"),
		netip.MustParsePrefix("240.0.0.0/4"),
		netip.MustParsePrefix("2001:db8::/32"),
	}
	for _, prefix := range blocked {
		if prefix.Contains(address) {
			return false
		}
	}
	return true
}

func dialHTTPProxyTunnel(ctx context.Context, rawProxyURL, target string) (net.Conn, error) {
	u, err := url.Parse(rawProxyURL)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return nil, errors.New("unsupported proxy transport")
	}
	dialer := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
	proxyConn, err := dialer.DialContext(ctx, "tcp", u.Host)
	if err != nil {
		return nil, err
	}
	if u.Scheme == "https" {
		tlsConn := tls.Client(proxyConn, &tls.Config{ServerName: u.Hostname(), MinVersion: tls.VersionTLS12})
		if err := tlsConn.HandshakeContext(ctx); err != nil {
			proxyConn.Close()
			return nil, err
		}
		proxyConn = tlsConn
	}
	req := &http.Request{Method: http.MethodConnect, URL: &url.URL{Opaque: target}, Host: target, Header: make(http.Header)}
	if u.User != nil {
		password, _ := u.User.Password()
		req.Header.Set("Proxy-Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte(u.User.Username()+":"+password)))
	}
	if err := req.WriteProxy(proxyConn); err != nil {
		proxyConn.Close()
		return nil, err
	}
	reader := bufio.NewReader(proxyConn)
	response, err := http.ReadResponse(reader, req)
	if err != nil {
		proxyConn.Close()
		return nil, err
	}
	if response.StatusCode != http.StatusOK {
		if response.Body != nil {
			response.Body.Close()
		}
		proxyConn.Close()
		return nil, fmt.Errorf("proxy connect status %d", response.StatusCode)
	}
	// A successful CONNECT response turns the underlying connection into the
	// tunnel. net/http may represent that stream as response.Body; closing it
	// here can close proxyConn before the first TLS byte is relayed.
	if reader.Buffered() > 0 {
		return &bufferedNetConn{Conn: proxyConn, reader: reader}, nil
	}
	return proxyConn, nil
}

func desktopProxyURLSupported(rawProxyURL string) bool {
	u, err := url.Parse(rawProxyURL)
	if err != nil || u.Host == "" {
		return false
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https", "socks5":
		return true
	default:
		return false
	}
}

func dialProxyTunnel(ctx context.Context, rawProxyURL, target string) (net.Conn, error) {
	u, err := url.Parse(rawProxyURL)
	if err != nil || u.Host == "" {
		return nil, errors.New("invalid proxy transport")
	}
	if strings.EqualFold(u.Scheme, "socks5") {
		var auth *xnetproxy.Auth
		if u.User != nil {
			password, _ := u.User.Password()
			auth = &xnetproxy.Auth{User: u.User.Username(), Password: password}
		}
		forward := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
		dialer, dialErr := xnetproxy.SOCKS5("tcp", u.Host, auth, forward)
		if dialErr != nil {
			return nil, dialErr
		}
		contextDialer, ok := dialer.(xnetproxy.ContextDialer)
		if !ok {
			return nil, errors.New("socks5 dialer does not support cancellation")
		}
		return contextDialer.DialContext(ctx, "tcp", target)
	}
	return dialHTTPProxyTunnel(ctx, rawProxyURL, target)
}

type bufferedNetConn struct {
	net.Conn
	reader *bufio.Reader
}

func (c *bufferedNetConn) Read(p []byte) (int, error) { return c.reader.Read(p) }

func proxyDesktopEgress(sessionID string, ws *websocket.Conn, upstream net.Conn, deadline time.Time) {
	done := make(chan struct{}, 2)
	go func() {
		defer func() { done <- struct{}{} }()
		buffer := make([]byte, 32*1024)
		for time.Now().Before(deadline) {
			ioDeadline := desktopEgressIODeadline(time.Now(), deadline)
			_ = upstream.SetReadDeadline(ioDeadline)
			n, err := upstream.Read(buffer)
			if n > 0 {
				if !consumeDesktopEgressBudget(sessionID, int64(n)) {
					return
				}
				_ = ws.SetWriteDeadline(desktopEgressIODeadline(time.Now(), deadline))
				if writeErr := ws.WriteMessage(websocket.BinaryMessage, buffer[:n]); writeErr != nil {
					return
				}
			}
			if err != nil {
				return
			}
		}
	}()
	go func() {
		defer func() { done <- struct{}{} }()
		for time.Now().Before(deadline) {
			_ = ws.SetReadDeadline(desktopEgressIODeadline(time.Now(), deadline))
			messageType, payload, err := ws.ReadMessage()
			if err != nil {
				return
			}
			if messageType != websocket.BinaryMessage {
				return
			}
			if !consumeDesktopEgressBudget(sessionID, int64(len(payload))) {
				return
			}
			_ = upstream.SetWriteDeadline(desktopEgressIODeadline(time.Now(), deadline))
			if _, err := upstream.Write(payload); err != nil {
				return
			}
		}
	}()
	<-done
}

func (h *DesktopLoginHandler) SessionStatus(c *gin.Context) {
	actor := middleware.MustDesktopActor(c)
	status, err := h.Desktop.GetStatus(c.Request.Context(), actor.TenantID, actor.UserID, actor.DeviceID, c.Param("id"))
	if err != nil {
		h.sessionError(c, err)
		return
	}
	c.JSON(http.StatusOK, status)
}

func (h *DesktopLoginHandler) PendingSession(c *gin.Context) {
	actor := middleware.MustDesktopActor(c)
	if !desktopSupportsConfirmation(actor.ClientVersion) {
		c.JSON(http.StatusOK, gin.H{"item": nil})
		return
	}
	item, err := h.Desktop.PendingSessionForDevice(c.Request.Context(), actor.TenantID, actor.UserID, actor.DeviceID)
	if err != nil {
		h.sessionError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"item": item})
}

func (h *DesktopLoginHandler) ConfirmCandidate(c *gin.Context) {
	actor := middleware.MustDesktopActor(c)
	if h.rejectManagedDesktopSession(c, actor, c.Param("id")) {
		return
	}
	if !desktopSupportsConfirmation(actor.ClientVersion) {
		desktopError(c, http.StatusUpgradeRequired, "client_upgrade_required", "人工确认登录态需要升级到 0.1.15 或更高版本")
		return
	}
	status, err := h.Desktop.ConfirmCandidate(c.Request.Context(), actor.TenantID, actor.UserID, actor.DeviceID,
		c.Param("id"), platformaccount.StatusHealthy, desktopManualConfirmationNote, nil)
	if err != nil {
		h.sessionError(c, err)
		return
	}
	if status.ResultAccountID > 0 {
		if h.Selfmedia != nil {
			_ = h.Selfmedia.DiscardAccountBrowserContexts(status.ResultAccountID)
		}
		if h.Metric != nil {
			_ = h.Metric.DiscardAccountBrowserContexts(status.ResultAccountID)
		}
	}
	c.JSON(http.StatusOK, status)
}

func (h *DesktopLoginHandler) CancelSession(c *gin.Context) {
	actor := middleware.MustDesktopActor(c)
	if err := h.Desktop.Cancel(c.Request.Context(), actor.TenantID, actor.UserID, actor.DeviceID, c.Param("id")); err != nil {
		h.sessionError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

func (h *DesktopLoginHandler) RevokeCurrentDevice(c *gin.Context) {
	actor := middleware.MustDesktopActor(c)
	if err := h.Desktop.RevokeDevice(c.Request.Context(), actor.TenantID, actor.UserID, false, actor.DeviceID); err != nil {
		desktopError(c, http.StatusNotFound, "device_not_found", "设备不存在")
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

func (h *DesktopLoginHandler) PortalDevices(c *gin.Context) {
	claims := middleware.MustClaims(c)
	rows, err := h.Desktop.ListDevices(c.Request.Context(), claims.TenantID, claims.UserID, jwt.Role(claims.Role) == jwt.RoleOrgAdmin)
	if err != nil {
		desktopError(c, http.StatusInternalServerError, "device_list_failed", "读取设备失败")
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, gin.H{"items": rows})
}

func (h *DesktopLoginHandler) PortalRevokeDevice(c *gin.Context) {
	claims := middleware.MustClaims(c)
	if err := h.Desktop.RevokeDevice(c.Request.Context(), claims.TenantID, claims.UserID,
		jwt.Role(claims.Role) == jwt.RoleOrgAdmin, c.Param("id")); err != nil {
		desktopError(c, http.StatusNotFound, "device_not_found", "设备不存在或无权操作")
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

func (h *DesktopLoginHandler) validateCandidate(sessionID string) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	workerID := fmt.Sprintf("desktop-%d", time.Now().UnixNano())
	session, err := h.Desktop.ClaimForValidation(ctx, sessionID, workerID)
	if err != nil {
		return
	}
	fail := func(status, code, message string) {
		_ = h.Desktop.CompleteWithError(context.Background(), session.ID, workerID, status, code, message)
	}
	metricManaged := func() bool {
		if session.Kind != desktoplogin.KindMetric || h.Metric == nil {
			return false
		}
		managed, managedErr := h.Metric.MetricAccountManaged(session.TenantID)
		return managedErr != nil || managed
	}
	if metricManaged() {
		fail(desktoplogin.StatusFailed, "platform_account_managed", "AI 测评账号已切换为平台统一维护")
		return
	}
	confirmationSupported := session.ConfirmationSupported
	requireConfirmation := func(code, message string) {
		_ = recordDesktopValidationFallback(context.Background(), h.Desktop, confirmationSupported,
			session.ID, workerID, code, message)
	}
	if session.LockedEgress != desktoplogin.EgressLocal || session.ValidationSource != desktoplogin.EgressLocal ||
		session.LocalValidationDigest == "" || session.LocalValidatedAt == nil {
		fail(desktoplogin.StatusActionRequired, "client_upgrade_required", "本次会话缺少本机验活证据，请升级客户端后重新登录")
		return
	}
	if _, err = h.Desktop.CandidateBundle(session); err != nil {
		fail(desktoplogin.StatusFailed, "candidate_invalid", "候选登录态无法读取")
		return
	}
	if desktopOptionalSubjectPlatform(session.Kind, session.PlatformCode) &&
		session.PlatformSubjectHash == "" &&
		(session.Mode == desktoplogin.ModeRelogin || session.Mode == desktoplogin.ModeOpen) &&
		h.AccountSvc != nil {
		account, accountErr := h.AccountSvc.GetForPublish(session.TenantID, session.TargetAccountID)
		if accountErr == nil && account.IsPublicPool == 1 {
			fail(desktoplogin.StatusActionRequired, "platform_subject_unavailable",
				"公共账号需核对当前作者才能更新登录态；原登录态未变更")
			return
		}
	}
	accountID := session.TargetAccountID
	if accountID == 0 {
		accountID = -1
	}
	// A healthy Baijiahao shell is not proof that the candidate belongs to the
	// existing author. Its profile endpoint may reject a bare health request,
	// and legacy accounts can have no bound platform subject. Keep the old
	// credential until the person has seen the signed-in author and explicitly
	// confirms this replacement after login, including when health returned a
	// nickname. Other platforms retain their existing validation path.
	if desktopBaijiaReloginNeedsConfirmation(session.Kind, session.PlatformCode, session.Mode) {
		requireConfirmation("author_confirmation_required", "请核对百家号当前作者，确认后才保存到原账号")
		return
	}
	if desktopUnverifiedLoginNeedsConfirmation(session.Kind, session.PlatformCode,
		session.Mode, session.PlatformSubjectHash) {
		requireConfirmation("author_confirmation_required", "已检测到平台登录，请核对当前账号并确认保存；原登录态尚未变更")
		return
	}
	// Validation may take tens of seconds. Re-read the live source immediately
	// before the durable credential swap so an administrator's mid-session switch
	// to platform management cannot be raced by an older desktop session.
	if metricManaged() {
		fail(desktoplogin.StatusFailed, "platform_account_managed", "AI 测评账号已切换为平台统一维护")
		return
	}
	note := "桌面登录态已通过本机 Chrome 只读验活"
	if session.Mode == desktoplogin.ModeRelogin || session.Mode == desktoplogin.ModeOpen {
		err = h.Desktop.CommitRelogin(ctx, session.ID, workerID, platformaccount.StatusHealthy, note,
			nil)
	} else {
		name := desktopAccountName(session.LocalValidationAccount)
		if name == "" {
			name = session.PlatformCode + " 桌面登录账号"
		}
		err = h.Desktop.CommitCreate(ctx, session.ID, workerID, name, platformaccount.StatusHealthy, note,
			nil)
	}
	if err != nil {
		if h.Log != nil {
			h.Log.Warn("desktop credential commit rejected",
				zap.String("session", session.ID), zap.Int64("tenant", session.TenantID),
				zap.String("platform", session.PlatformCode), zap.String("mode", session.Mode),
				zap.Int64("locked_proxy_id", session.LockedProxyID), zap.Error(err))
		}
		retryConfirmation, status, code, message := desktopCommitDisposition(err, confirmationSupported)
		if retryConfirmation {
			requireConfirmation(code, message)
		} else {
			fail(status, code, message)
		}
		return
	}
	// Credential commit is durable at this point. Evict any browser context
	// created with the previous version so Portal "打开平台" and subsequent
	// jobs cannot keep using stale cookies/storage from process memory.
	if (session.Mode == desktoplogin.ModeRelogin || session.Mode == desktoplogin.ModeOpen) && accountID > 0 {
		var discardErr error
		switch session.Kind {
		case desktoplogin.KindSelfMedia:
			if h.Selfmedia != nil {
				discardErr = h.Selfmedia.DiscardAccountBrowserContexts(accountID)
			}
		case desktoplogin.KindMetric:
			if h.Metric != nil {
				discardErr = h.Metric.DiscardAccountBrowserContexts(accountID)
			}
		}
		if discardErr != nil && h.Log != nil {
			h.Log.Warn("desktop credential committed but cached browser context eviction failed",
				zap.Int64("tenant", session.TenantID), zap.Int64("account", accountID),
				zap.String("platform", session.PlatformCode), zap.Error(discardErr))
		}
	}
}

type desktopValidationFallbackRecorder interface {
	RequireConfirmation(ctx context.Context, sessionID, workerID, code, message string) error
	CompleteWithError(ctx context.Context, sessionID, workerID, status, code, message string) error
}

func recordDesktopValidationFallback(ctx context.Context, recorder desktopValidationFallbackRecorder, confirmationSupported bool,
	sessionID, workerID, code, message string) error {
	if confirmationSupported {
		return recorder.RequireConfirmation(ctx, sessionID, workerID, code, message)
	}
	return recorder.CompleteWithError(ctx, sessionID, workerID, desktoplogin.StatusActionRequired,
		code, "本机验活证据不足，原登录态未变更")
}

func desktopCommitDisposition(err error, confirmationSupported bool) (requireConfirmation bool, status, code, message string) {
	status, code, message = desktopCommitFailure(err)
	if !confirmationSupported || desktoplogin.IsTerminalCandidateCommitError(err) {
		return false, status, code, message
	}
	switch code {
	case "account_busy":
		message = "本机验活已通过，但账号仍有运行中的任务，登录态暂未保存；请稍后再次人工确认"
	default:
		code = "credential_save_retryable"
		message = "本机验活已通过，但系统暂未保存登录态；候选凭据已保留，可再次人工确认"
	}
	return true, desktoplogin.StatusConfirmationRequired, code, message
}

func desktopCommitFailure(err error) (status, code, message string) {
	status = desktoplogin.StatusFailed
	code = "credential_commit_failed"
	message = "登录态已验活，但系统未能保存账号；原登录态未变更"
	switch {
	case errors.Is(err, desktoplogin.ErrAccountManaged), errors.Is(err, metric.ErrPlatformAccountManaged):
		code = "platform_account_managed"
		message = "AI 测评账号已切换为平台统一维护，候选登录态未保存"
	case errors.Is(err, desktoplogin.ErrCredentialConflict):
		code = "credential_conflict"
		message = "登录态已验活，但账号已被其他登录更新；原登录态未变更，请刷新后重试"
	case errors.Is(err, desktoplogin.ErrPlatformSubject):
		code = "platform_subject_mismatch"
		message = "登录的第三方账号与原账号不一致；原登录态未变更"
	case errors.Is(err, desktoplogin.ErrCandidateInvalid):
		code = "candidate_invalid"
		message = "候选登录态已损坏，无法保存；请重新登录"
	case errors.Is(err, desktoplogin.ErrForbidden), errors.Is(err, desktoplogin.ErrNotFound), errors.Is(err, gorm.ErrRecordNotFound):
		code = "account_unavailable"
		message = "目标账号不存在或已无权访问，候选登录态未保存"
	case errors.Is(err, desktoplogin.ErrAccountBusy), errors.Is(err, selfmedia.ErrAccountPublishing), errors.Is(err, metric.ErrAccountHasActiveTask):
		status = desktoplogin.StatusActionRequired
		code = "account_busy"
		message = "登录态已验活，但相关账号仍有运行中的任务；原登录态未变更，请稍后重试"
	}
	return status, code, message
}

func desktopAccountName(value string) string {
	value = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return ' '
		}
		return r
	}, value)
	value = strings.Join(strings.Fields(value), " ")
	runes := []rune(value)
	if len(runes) > 120 {
		value = string(runes[:120])
	}
	return value
}

func desktopBaijiaReloginNeedsConfirmation(kind, platformCode, mode string) bool {
	return kind == desktoplogin.KindSelfMedia && platformCode == "baijiahao" &&
		(mode == desktoplogin.ModeRelogin || mode == desktoplogin.ModeOpen)
}

func desktopOptionalSubjectPlatform(kind, platformCode string) bool {
	return desktoplogin.OptionalSubjectPlatform(kind, platformCode)
}

func desktopUnverifiedLoginNeedsConfirmation(kind, platformCode, mode, subjectHash string) bool {
	return desktopOptionalSubjectPlatform(kind, platformCode) && subjectHash == "" &&
		(mode == desktoplogin.ModeRelogin || mode == desktoplogin.ModeOpen)
}

func (h *DesktopLoginHandler) manifests(ctx context.Context, _ int64, kind string) ([]desktoplogin.PlatformManifest, error) {
	items := make([]desktoplogin.PlatformManifest, 0)
	if kind == "" || kind == desktoplogin.KindSelfMedia {
		for _, spec := range selfmedia.All() {
			manifest := h.makeManifest(desktoplogin.KindSelfMedia, spec.Code, spec.Name, spec.LoginURL, spec.HomeURL, "builtin-v1")
			if strings.TrimSpace(manifest.HomeURL) == "" || len(manifest.AllowedOrigins) == 0 {
				continue
			}
			manifest.CanCreate = spec.CanLogin()
			manifest.AuthCookieNames = append([]string(nil), spec.AuthCookieNames...)
			manifest.RequiredCookieNames = append([]string(nil), spec.RequiredCookieNames...)
			switch spec.Code {
			case "qiehao":
				// Tencent writes userid and the first console token before its final
				// source-access exchange has settled. Wait for srcaccessToken as well,
				// otherwise the desktop context can be collected and closed with a
				// partial credential.
				manifest.AuthCookieGroups = [][]string{
					{"omtoken", "omaccesstoken"},
					{"srcaccessToken"},
					{"userid"},
				}
			case "taojianghu":
				manifest.AuthCookieGroups = [][]string{
					{"unb", "_nk_", "tracknick", "lgc"},
					{"cookie2", "cookie17", "sgcookie", "skt"},
				}
			}
			if len(manifest.AuthCookieNames) == 0 && len(manifest.AuthCookieGroups) == 0 {
				manifest.LoginRule = desktopSelfMediaLoginRule(spec.Code, spec.Name, spec.LoginURL, spec.HomeURL)
			}
			items = append(items, manifest)
		}
	}
	if kind == "" || kind == desktoplogin.KindMetric {
		rules, err := h.Rules.List(ctx, false, "")
		if err != nil {
			return nil, err
		}
		for _, rule := range rules {
			manifest := h.makeManifest(desktoplogin.KindMetric, rule.PlatformCode, rule.PlatformName,
				rule.LoginURL, rule.HomeURL, rule.UpdatedAt.UTC().Format(time.RFC3339Nano))
			if strings.TrimSpace(manifest.HomeURL) == "" || len(manifest.AllowedOrigins) == 0 {
				continue
			}
			manifest.CanCreate = rule.Enabled == 1
			manifest.LoginRule = desktopMetricLoginRule(rule)
			items = append(items, manifest)
		}
	}
	return items, nil
}

func desktopSelfMediaLoginRule(code, name, loginURL, homeURL string) json.RawMessage {
	checks := map[string]string{
		"sohu":      `() => !location.hostname.includes('passport.sohu.com') && location.pathname.includes('/mpfe/v4/')`,
		"netease":   `() => location.hostname === 'mp.163.com' && !location.href.toLowerCase().includes('/login') && !!document.querySelector('.user-name,.userInfo,[class*=avatar],.header-user,[class*=nickname]')`,
		"eastmoney": `() => !/usercenter\.html|exaccount|backurl=/i.test(location.href) && !!document.querySelector('.user-info,.avator-wrap,.nick-name,a[href*="content/articlelist"]')`,
		"topnews":   `() => !!document.querySelector('[class*=avatar]') && !!document.querySelector('.navbar,[class*=sideBar]')`,
		"yidian":    `() => !!document.querySelector('[class*=avatar],[class*=user-name],a[href*=logout]') && !document.querySelector('form.status-panel.login input[name=username]')`,
		"tonghuashun": `() => {
			if (location.hostname === 'upass.10jqka.com.cn' || location.hostname !== 't.10jqka.com.cn' || location.href.toLowerCase().includes('/login')) return false;
			const visible = selector => [...document.querySelectorAll(selector)].some(node => node.getClientRects().length && getComputedStyle(node).visibility !== 'hidden');
			return !visible('input[type=password],.login-box,.login-dialog,iframe[src*="upass.10jqka.com.cn"]') &&
				visible('.creator-nav,.creation-nav,nav a[href*="/newcircle/creation/"],.user-info,.user-name,[class*=nickname],a[href*=logout]');
		}`,
	}
	check := checks[code]
	if check == "" {
		return nil
	}
	payload, err := json.Marshal(map[string]any{
		"platform_code": code,
		"platform_name": name,
		"home_url":      homeURL,
		"login_url":     loginURL,
		"login_check":   map[string]any{"js": check},
	})
	if err != nil {
		return nil
	}
	return payload
}

// desktopMetricLoginRule exposes only the read-only login detector used by the
// desktop sidecar. A separate composer field is read only and cannot be used
// as a send target; input/send selectors and publishing fields remain absent.
func desktopMetricLoginRule(rule *metricrule.Rule) json.RawMessage {
	if rule == nil {
		return nil
	}
	type safeRule struct {
		PlatformCode      string          `json:"platform_code"`
		PlatformName      string          `json:"platform_name"`
		HomeURL           string          `json:"home_url"`
		LoginURL          string          `json:"login_url"`
		LoggedInSelectors json.RawMessage `json:"logged_in_selectors,omitempty"`
		ComposerSelectors json.RawMessage `json:"login_composer_selectors,omitempty"`
		LoggedInCheckJS   string          `json:"logged_in_check_js,omitempty"`
		LoginPrepareSteps json.RawMessage `json:"login_prepare_steps,omitempty"`
		LoginCheck        json.RawMessage `json:"login_check,omitempty"`
	}
	payload, err := json.Marshal(safeRule{
		PlatformCode: rule.PlatformCode, PlatformName: rule.PlatformName,
		HomeURL: rule.HomeURL, LoginURL: rule.LoginURL,
		LoggedInSelectors: rule.LoggedInSelectors, LoggedInCheckJS: rule.LoggedInCheckJS,
		ComposerSelectors: rule.InputSelectors,
		LoginPrepareSteps: rule.LoginPrepareSteps, LoginCheck: rule.LoginCheck,
	})
	if err != nil {
		return nil
	}
	return payload
}

func (h *DesktopLoginHandler) manifest(ctx context.Context, tenantID int64, kind, code string) (desktoplogin.PlatformManifest, bool, error) {
	items, err := h.manifests(ctx, tenantID, kind)
	if err != nil {
		return desktoplogin.PlatformManifest{}, false, err
	}
	for _, item := range items {
		if item.PlatformCode == code {
			return item, true, nil
		}
	}
	return desktoplogin.PlatformManifest{}, false, nil
}

func (h *DesktopLoginHandler) makeManifest(kind, code, name, loginURL, homeURL, ruleVersion string) desktoplogin.PlatformManifest {
	// The server's selfmedia specs and enabled metric rules are the source of
	// truth. Every returned platform is available to the desktop client by
	// default; signed local validation still decides whether a captured login
	// state can actually be committed.
	compatibility := "testing"
	originValues := []string{loginURL, homeURL}
	originValues = append(originValues, desktoplogin.BuiltinPlatformAllowedOrigins(kind, code)...)
	originValues = append(originValues, h.platformAllowedOrigins(kind, code)...)
	return desktoplogin.PlatformManifest{Kind: kind, PlatformCode: code, Name: name,
		Compatibility: compatibility, LoginURL: loginURL, HomeURL: desktopHomeURL(homeURL, loginURL), AllowedOrigins: desktopAllowedOrigins(originValues...),
		RuleVersion: ruleVersion, BundleSchemaVersion: desktoplogin.BundleSchemaVersion,
		MinClientVersion: h.minimumClientVersion()}
}

func (h *DesktopLoginHandler) platformCodes(ctx context.Context, kind string) ([]string, error) {
	items, err := h.manifests(ctx, 0, kind)
	if err != nil {
		return nil, err
	}
	codes := make([]string, 0, len(items))
	for _, item := range items {
		codes = append(codes, item.PlatformCode)
	}
	return codes, nil
}

func (h *DesktopLoginHandler) platformAllowedOrigins(kind, code string) []string {
	var values map[string][]string
	if h.Settings == nil || json.Unmarshal([]byte(h.Settings.String(desktoplogin.SettingsCategory, desktoplogin.KeyPlatformAllowedOrigins)), &values) != nil {
		return nil
	}
	return values[kind+":"+code]
}

func (h *DesktopLoginHandler) minimumClientVersion() string {
	if h.Settings == nil {
		return desktoplogin.DefaultMinimumClient
	}
	return effectiveDesktopMinimum(h.Settings.String(desktoplogin.SettingsCategory, desktoplogin.KeyMinimumClientVersion))
}

func effectiveDesktopMinimum(configured string) string {
	configured = strings.TrimSpace(configured)
	// Never allow a stale settings row to lower the local-validation safety
	// floor. Login, open and check flows require the system Chrome protocol
	// introduced in 0.2.101.
	if configured == "" || compareDesktopVersion(configured, desktoplogin.DefaultMinimumClient) < 0 {
		return desktoplogin.DefaultMinimumClient
	}
	return configured
}

func (h *DesktopLoginHandler) entranceAgentID(c *gin.Context) int64 {
	if h.Branding == nil {
		return 0
	}
	if resolved, _ := h.Branding.ResolveByHost(c.Request.Host); resolved != nil {
		return resolved.AgentTenantID
	}
	return 0
}

func (h *DesktopLoginHandler) sessionError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, desktoplogin.ErrAccountManaged), errors.Is(err, metric.ErrPlatformAccountManaged):
		desktopError(c, http.StatusForbidden, "platform_account_managed", "AI 测评账号由平台统一维护，企业端不可操作")
	case errors.Is(err, desktoplogin.ErrNotFound):
		desktopError(c, http.StatusNotFound, "session_not_found", "登录会话不存在")
	case errors.Is(err, desktoplogin.ErrForbidden):
		desktopError(c, http.StatusForbidden, "forbidden", "无权操作该账号")
	case errors.Is(err, desktoplogin.ErrAccountBusy):
		desktopError(c, http.StatusConflict, "account_busy", "账号正在执行任务，请稍后再次确认")
	case errors.Is(err, desktoplogin.ErrCredentialConflict), errors.Is(err, desktoplogin.ErrIdempotencyConflict), errors.Is(err, desktoplogin.ErrInvalidTransition):
		desktopError(c, http.StatusConflict, "credential_conflict", "账号或登录会话已被其它操作更新")
	case errors.Is(err, desktoplogin.ErrStoredBundleInvalid):
		desktopError(c, http.StatusConflict, "stored_bundle_invalid", "原账号的历史登录态无法打开，请使用“重登”在本机 Chrome 重新登录；原登录态未变更")
	case errors.Is(err, desktoplogin.ErrBundleTooLarge), errors.Is(err, desktoplogin.ErrStorageTooLarge),
		errors.Is(err, desktoplogin.ErrTooManyCookies), errors.Is(err, desktoplogin.ErrInvalidBundle),
		errors.Is(err, desktoplogin.ErrCredentialDomain), errors.Is(err, desktoplogin.ErrUnsupportedBundleVer),
		errors.Is(err, desktoplogin.ErrCandidateInvalid), errors.Is(err, desktoplogin.ErrLocalValidation):
		desktopError(c, http.StatusBadRequest, "invalid_bundle", "登录态不符合平台安全规则")
	case errors.Is(err, desktoplogin.ErrSessionExpired):
		desktopError(c, http.StatusGone, "session_expired", "登录会话已过期")
	case errors.Is(err, desktoplogin.ErrProxyUnavailable):
		desktopError(c, http.StatusServiceUnavailable, "proxy_unavailable", "当前没有可用的云端登录出口，请联系管理员检查代理池")
	case errors.Is(err, desktoplogin.ErrEgressToken):
		desktopError(c, http.StatusTooManyRequests, "egress_token_unavailable", "登录隧道连接过多或令牌已失效，请重试")
	case errors.Is(err, desktoplogin.ErrEgressDisabled):
		desktopError(c, http.StatusGone, "egress_disabled", "服务器登录隧道已停用，请升级桌面客户端并使用本机网络")
	default:
		if h.Log != nil {
			h.Log.Warn("desktop login request failed", zap.Error(err))
		}
		desktopError(c, http.StatusBadRequest, "desktop_login_failed", "桌面登录操作失败")
	}
}

func desktopSupportsConfirmation(version string) bool {
	return compareDesktopVersion(version, "0.1.15") >= 0
}

func (h *DesktopLoginHandler) accountError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, desktoplogin.ErrAccountManaged), errors.Is(err, metric.ErrPlatformAccountManaged):
		desktopError(c, http.StatusForbidden, "platform_account_managed", "AI 测评账号由平台统一维护，企业端不可操作")
	case errors.Is(err, desktoplogin.ErrNotFound), errors.Is(err, gorm.ErrRecordNotFound):
		desktopError(c, http.StatusNotFound, "account_not_found", "账号不存在")
	case errors.Is(err, desktoplogin.ErrForbidden):
		desktopError(c, http.StatusForbidden, "forbidden", "无权操作该账号")
	case errors.Is(err, desktoplogin.ErrAccountBusy), errors.Is(err, desktoplogin.ErrCredentialConflict):
		desktopError(c, http.StatusConflict, "account_busy", "账号正在登录或打开平台，请关闭窗口后重试")
	case errors.Is(err, desktoplogin.ErrPlatformMismatch):
		desktopError(c, http.StatusBadRequest, "account_kind_mismatch", "账号类型与平台不匹配")
	default:
		if h.Log != nil {
			h.Log.Warn("desktop account operation failed", zap.Error(err))
		}
		desktopError(c, http.StatusBadRequest, "account_operation_failed", "账号操作失败")
	}
}

func desktopHomeURL(homeURL, loginURL string) string {
	if strings.TrimSpace(homeURL) != "" {
		return homeURL
	}
	return loginURL
}

func desktopAllowedOrigins(values ...string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(values))
	for _, value := range values {
		u, err := url.Parse(strings.TrimSpace(value))
		if err != nil || u.Scheme != "https" || u.Host == "" {
			continue
		}
		origin := "https://" + strings.ToLower(u.Host)
		if !seen[origin] {
			seen[origin] = true
			out = append(out, origin)
		}
	}
	return out
}

func decodeDesktopPublicKey(value string) ([]byte, error) {
	value = strings.TrimSpace(value)
	key, err := base64.RawStdEncoding.DecodeString(value)
	if err != nil {
		key, err = base64.StdEncoding.DecodeString(value)
	}
	if err != nil {
		key, err = base64.RawURLEncoding.DecodeString(value)
	}
	if err != nil || len(key) != ed25519.PublicKeySize {
		return nil, desktoplogin.ErrInvalidPublicKey
	}
	return key, nil
}

func compareDesktopVersion(current, minimum string) int {
	parse := func(value string) []int {
		value = strings.TrimPrefix(strings.TrimSpace(value), "v")
		parts := strings.SplitN(value, "-", 2)
		pieces := strings.Split(parts[0], ".")
		out := make([]int, 3)
		for i := 0; i < len(out) && i < len(pieces); i++ {
			out[i], _ = strconv.Atoi(pieces[i])
		}
		return out
	}
	a, b := parse(current), parse(minimum)
	for i := range a {
		if a[i] < b[i] {
			return -1
		}
		if a[i] > b[i] {
			return 1
		}
	}
	return 0
}

func desktopError(c *gin.Context, status int, code, message string) {
	c.Header("Cache-Control", "no-store")
	c.JSON(status, gin.H{"code": code, "error": message})
}
