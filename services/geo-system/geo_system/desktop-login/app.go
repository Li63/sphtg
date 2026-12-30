package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	stdruntime "runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	wailsruntime "github.com/wailsapp/wails/v2/pkg/runtime"

	"github.com/yuanxujie/geo-system/desktop-login/internal/api"
	"github.com/yuanxujie/geo-system/desktop-login/internal/auth"
	"github.com/yuanxujie/geo-system/desktop-login/internal/browser"
	"github.com/yuanxujie/geo-system/desktop-login/internal/credential"
	"github.com/yuanxujie/geo-system/desktop-login/internal/egress"
	"github.com/yuanxujie/geo-system/desktop-login/internal/identity"
	"github.com/yuanxujie/geo-system/desktop-login/internal/securestore"
	"github.com/yuanxujie/geo-system/desktop-login/internal/sidecar"
	"github.com/yuanxujie/geo-system/desktop-login/internal/version"
)

type App struct {
	mu            sync.Mutex
	sessionMu     sync.Mutex
	launchMu      sync.Mutex
	refreshMu     sync.Mutex
	ctx           context.Context
	store         securestore.Store
	identity      *identity.Identity
	identityOnce  sync.Once
	identityState string
	restoreStage  string
	auth          auth.MemoryState
	api           *api.Client
	origin        *url.URL
	sidecar       sidecarClient
	publisher     *PublishCoordinator
	metric        *metricCoordinator
	startEgress   func(*api.Client, api.LoginSession) (io.Closer, string, error)
	runs          map[api.ID]*loginRun
	detectBrowser func() browser.Status
	openExternal  func(context.Context, string)
}

// sidecarClient is the native browser boundary used by App. Production keeps
// using sidecar.Client while offline workflow tests can avoid Chrome and child
// processes entirely.
type sidecarClient interface {
	SetBrowserPath(string) error
	Open(context.Context, sidecar.OpenParams) (*sidecar.Status, error)
	OpenAuthenticated(context.Context, sidecar.OpenAuthenticatedParams) (*sidecar.Status, error)
	Status(context.Context, string) (*sidecar.Status, error)
	Confirm(context.Context, string) (*sidecar.Status, error)
	Collect(context.Context, string) (*sidecar.CollectResult, error)
	CloseSession(context.Context, string) error
	Close() error
}

type loginRun struct {
	Session   api.LoginSession
	Mode      string
	AccountID int64
	Egress    io.Closer
	Uploading bool
	// UploadAttempted is set before the credential request leaves the process.
	// It prevents shutdown from cancelling a server session whose response was lost.
	UploadAttempted bool
	UploadUncertain bool
	Uploaded        bool
	LocalLost       bool
}

const localSessionLostMessage = "本地登录窗口异常退出，本次同步已取消，请重新打开登录窗口"
const localOpenSessionLostMessage = "平台窗口已关闭，本次修改未保存，原登录态保持不变"
const uncertainUploadPreservedMessage = "本地登录窗口已退出，上次登录态上传结果暂时无法确认；服务端候选已保留，请稍后重试"

type LoginInput struct {
	Email    string `json:"email"`
	Password string `json:"password"`
}

type OriginInspection struct {
	Origin    string `json:"origin"`
	Host      string `json:"host"`
	BrandName string `json:"brand_name"`
	Matched   bool   `json:"matched"`
	LoginURL  string `json:"login_url"`
}

type SessionInput struct {
	Kind                       string `json:"kind"`
	PlatformCode               string `json:"platform_code"`
	Mode                       string `json:"mode"`
	TargetAccountID            int64  `json:"target_account_id"`
	ConfirmUnverifiableSubject bool   `json:"confirm_unverifiable_subject"`
}

type AccountInput struct {
	Kind      string `json:"kind"`
	AccountID int64  `json:"account_id"`
}

type RenameAccountInput struct {
	Kind        string `json:"kind"`
	AccountID   int64  `json:"account_id"`
	AccountName string `json:"account_name"`
}

type OpenPlatformView struct {
	ID        api.ID               `json:"id"`
	Status    string               `json:"status"`
	ExpiresAt time.Time            `json:"expires_at"`
	Manifest  api.PlatformManifest `json:"manifest"`
	AccountID int64                `json:"account_id"`
	Mode      string               `json:"mode"`
}

type SessionProgress struct {
	Server   api.SessionStatus `json:"server"`
	Local    sidecar.Status    `json:"local"`
	Uploaded bool              `json:"uploaded"`
}

type AuthView struct {
	Authenticated bool      `json:"authenticated"`
	Origin        string    `json:"origin"`
	DeviceID      string    `json:"device_id"`
	ExpiresAt     time.Time `json:"expires_at"`
	User          auth.User `json:"user"`
}

type DeviceSecurityView struct {
	Status string `json:"status"`
}

type RestoreProgressView struct {
	Stage string `json:"stage"`
}

type BrowserStatus struct {
	Available   bool   `json:"available"`
	BrowserName string `json:"browser_name"`
	DownloadURL string `json:"download_url"`
}

func NewApp() (*App, error) {
	store, err := newAppSecureStore()
	if err != nil {
		return nil, err
	}
	logger := sidecar.NewLifecycleLogger()
	return &App{
		store: store, identityState: "waiting_for_keychain",
		sidecar:       sidecar.New(sidecar.DefaultPath(), logger),
		runs:          make(map[api.ID]*loginRun),
		detectBrowser: browser.Detect,
		openExternal:  wailsruntime.BrowserOpenURL,
	}, nil
}

func (a *App) Startup(ctx context.Context) {
	a.mu.Lock()
	a.ctx = ctx
	a.mu.Unlock()
}

// DomReady runs only after Wails has created the window. Keychain may wait for
// a system authorization prompt, so its read must never block app startup.
func (a *App) DomReady(context.Context) {
	a.identityOnce.Do(func() { go a.loadDeviceIdentity() })
}

func (a *App) loadDeviceIdentity() {
	deviceIdentity, err := identity.LoadOrCreate(a.store)
	a.mu.Lock()
	defer a.mu.Unlock()
	if err != nil {
		a.identityState = "unavailable"
		return
	}
	a.identity = deviceIdentity
	a.identityState = "ready"
}

func (a *App) DeviceSecurityState() DeviceSecurityView {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.identity != nil {
		return DeviceSecurityView{Status: "ready"}
	}
	if a.identityState == "unavailable" {
		return DeviceSecurityView{Status: "unavailable"}
	}
	return DeviceSecurityView{Status: "waiting_for_keychain"}
}

func (a *App) deviceIdentity() (*identity.Identity, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.identity != nil {
		return a.identity, nil
	}
	if a.identityState == "unavailable" {
		return nil, errors.New("设备密钥不可用，请检查系统安全存储授权并重新打开客户端")
	}
	return nil, errors.New("正在等待设备密钥授权；如有 macOS 钥匙串提示，请允许访问")
}

func (a *App) Shutdown(context.Context) {
	// Serialise shutdown with session launch. Otherwise Chrome can finish
	// opening after shutdown has already drained runs, leaving its loopback
	// proxy alive until the server session expires.
	a.launchMu.Lock()
	defer a.launchMu.Unlock()
	a.clearMetricMonitor()
	a.stopPublishCoordinator()
	a.cancelAllSessions()
	a.shutdownLocal()
	a.cleanupPublishAssets()
}

func (a *App) Login(input LoginInput) (*AuthView, error) {
	base, err := enterpriseBase()
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(input.Email) == "" || input.Password == "" {
		return nil, errors.New("请输入邮箱和密码")
	}
	deviceIdentity, err := a.deviceIdentity()
	if err != nil {
		return nil, err
	}
	client := api.New(base)
	client.SetClientVersion(version.Client)
	client.SetDeviceIdentity("", deviceIdentity.Signer())
	hostname, _ := os.Hostname()
	ctx, cancel := context.WithTimeout(a.context(), 30*time.Second)
	defer cancel()
	response, err := client.Login(ctx, api.LoginRequest{
		Email: input.Email, Password: input.Password, DeviceName: hostname,
		OS: stdruntime.GOOS, ClientVersion: version.Client,
		DevicePublicKey: deviceIdentity.PublicKeyBase64(),
	})
	if err != nil {
		return nil, err
	}
	if response.AccessToken == "" || response.RefreshToken == "" || response.DeviceID == "" {
		return nil, errors.New("企业服务返回的设备登录信息不完整")
	}
	client.SetDeviceIdentity(response.DeviceID, deviceIdentity.Signer())
	if err := auth.SaveRefresh(a.store, auth.PersistedRefresh{
		Origin: base.String(), DeviceID: response.DeviceID, RefreshToken: response.RefreshToken,
		RefreshExpiresAt: response.RefreshExpiresAt,
	}); err != nil {
		return nil, fmt.Errorf("安全保存设备会话失败: %w", err)
	}
	client.SetAccessToken(response.AccessToken)
	a.auth.Set(response.AccessToken, response.AccessExpiresAt, response.User, response.DeviceID)
	a.mu.Lock()
	a.api = client
	a.origin = base
	a.mu.Unlock()
	a.startPublishCoordinator()
	return a.authView(), nil
}

// InspectOrigin returns the product-compiled enterprise endpoint and its
// public brand identity. Desktop users cannot redirect credentials elsewhere.
func (a *App) InspectOrigin() (*OriginInspection, error) {
	base, err := enterpriseBase()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(a.context(), 15*time.Second)
	defer cancel()
	branding, err := api.New(base).Branding(ctx)
	if err != nil {
		return nil, err
	}
	name := strings.TrimSpace(branding.BrandName)
	if name == "" {
		name = base.Hostname()
	}
	return &OriginInspection{Origin: base.String(), Host: base.Hostname(), BrandName: name, Matched: branding.Matched, LoginURL: portalLoginURL(base)}, nil
}

// RestoreProgress reports only fixed stage names. Keychain calls are synchronous
// and cannot be interrupted by the network request's context deadline.
func (a *App) RestoreProgress() RestoreProgressView {
	a.mu.Lock()
	defer a.mu.Unlock()
	return RestoreProgressView{Stage: a.restoreStage}
}

func (a *App) setRestoreStage(stage string) {
	a.mu.Lock()
	a.restoreStage = stage
	a.mu.Unlock()
}

// Restore exchanges the protected refresh token for a memory-only access token.
func (a *App) Restore() (*AuthView, error) {
	// A restored device rotates the same refresh/access pair used by client().
	// Serialize both paths so a waiting login session cannot retain the client
	// captured before that rotation.
	a.refreshMu.Lock()
	err := a.restoreDeviceSession()
	a.refreshMu.Unlock()
	if err != nil {
		return nil, err
	}
	// Starting the publisher can wait for its previous loop. Keep that wait
	// outside refreshMu because the previous loop may itself need client().
	a.startPublishCoordinator()
	a.setRestoreStage("complete")
	return a.authView(), nil
}

func (a *App) restoreDeviceSession() error {
	a.setRestoreStage("reading_session")
	base, err := enterpriseBase()
	if err != nil {
		return err
	}
	deviceIdentity, err := a.deviceIdentity()
	if err != nil {
		return err
	}
	stored, err := auth.LoadRefresh(a.store)
	if err != nil {
		return errors.New("没有可恢复的设备会话，请使用邮箱密码登录")
	}
	if stored.Origin != base.String() {
		return errors.New("保存的设备会话不属于当前企业地址")
	}
	client := api.New(base)
	client.SetClientVersion(version.Client)
	client.SetDeviceIdentity(stored.DeviceID, deviceIdentity.Signer())
	a.setRestoreStage("refreshing_session")
	ctx, cancel := context.WithTimeout(a.context(), 30*time.Second)
	defer cancel()
	response, err := client.Refresh(ctx, api.RefreshRequest{DeviceID: stored.DeviceID, RefreshToken: stored.RefreshToken})
	if err != nil {
		return err
	}
	if response.AccessToken == "" {
		return errors.New("企业服务未返回 access token")
	}
	refreshToken := stored.RefreshToken
	refreshExpiry := stored.RefreshExpiresAt
	if response.RefreshToken != "" {
		refreshToken = response.RefreshToken
		refreshExpiry = response.RefreshExpiresAt
	}
	deviceID := response.DeviceID
	if deviceID == "" {
		deviceID = stored.DeviceID
	}
	client.SetDeviceIdentity(deviceID, deviceIdentity.Signer())
	a.setRestoreStage("saving_session")
	if err := auth.SaveRefresh(a.store, auth.PersistedRefresh{
		Origin: base.String(), DeviceID: deviceID, RefreshToken: refreshToken,
		RefreshExpiresAt: refreshExpiry,
	}); err != nil {
		return err
	}
	client.SetAccessToken(response.AccessToken)
	a.auth.Set(response.AccessToken, response.AccessExpiresAt, response.User, deviceID)
	a.mu.Lock()
	a.api = client
	a.origin = base
	a.mu.Unlock()
	return nil
}

func (a *App) AuthState() AuthView { return *a.authView() }

// BrowserStatus reports whether the supported system browser is available.
// The executable path remains private to the native process.
func (a *App) BrowserStatus() BrowserStatus {
	status := a.currentBrowser()
	return BrowserStatus{
		Available: status.Available, BrowserName: status.BrowserName,
		DownloadURL: browser.ChromeDownloadURL,
	}
}

// OpenChromeDownload opens only the compiled-in official Chrome download URL.
// No frontend-provided URL is accepted.
func (a *App) OpenChromeDownload() {
	opener := a.openExternal
	if opener == nil {
		opener = wailsruntime.BrowserOpenURL
	}
	opener(a.context(), browser.ChromeDownloadURL)
}

func (a *App) Platforms() ([]api.PlatformManifest, error) {
	client, err := a.client()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(a.context(), 30*time.Second)
	defer cancel()
	return client.Platforms(ctx)
}

func (a *App) Accounts(kind string) ([]api.AccountView, error) {
	client, err := a.client()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(a.context(), 30*time.Second)
	defer cancel()
	return client.Accounts(ctx, kind)
}

// PendingSession restores an uploaded server-side candidate after the desktop
// process restarts. Uploaded sessions never need a live sidecar browser.
func (a *App) PendingSession() (*api.PendingSession, error) {
	a.sessionMu.Lock()
	defer a.sessionMu.Unlock()

	client, err := a.client()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(a.context(), 30*time.Second)
	defer cancel()
	pending, err := client.PendingSession(ctx)
	if err != nil || pending == nil {
		return pending, err
	}

	a.mu.Lock()
	if a.runs == nil {
		a.runs = make(map[api.ID]*loginRun)
	}
	if existing := a.runs[pending.ID]; existing != nil {
		existing.Session = pending.Session()
		existing.Mode = pending.Mode
		existing.AccountID = pending.TargetAccountID
		existing.Uploading = false
		existing.UploadAttempted = true
		existing.UploadUncertain = false
		existing.Uploaded = true
		existing.LocalLost = false
	} else if len(a.runs) == 0 {
		a.runs[pending.ID] = &loginRun{
			Session: pending.Session(), Mode: pending.Mode,
			AccountID: pending.TargetAccountID, UploadAttempted: true,
			UploadUncertain: false, Uploaded: true,
		}
	} else {
		a.mu.Unlock()
		return nil, errors.New("已有本地 Chrome 会话进行中，请先结束当前会话")
	}
	a.mu.Unlock()
	return pending, nil
}

func (a *App) CheckAccount(input AccountInput) (*api.AccountView, error) {
	a.launchMu.Lock()
	defer a.launchMu.Unlock()
	if err := validateAccountInput(input); err != nil {
		return nil, err
	}
	if a.publishTaskActive() {
		return nil, errors.New("桌面发布任务正在使用浏览器，请先完成或停止发布")
	}
	browserStatus := a.currentBrowser()
	if !browserStatus.Available || strings.TrimSpace(browserStatus.ExecutablePath) == "" {
		return nil, errors.New("未检测到 Google Chrome，请先下载安装")
	}
	if err := a.sidecar.SetBrowserPath(browserStatus.ExecutablePath); err != nil {
		return nil, err
	}
	if a.hasActiveSession() {
		return nil, errors.New("已有本地 Chrome 会话进行中，请先结束当前会话")
	}
	client, err := a.client()
	if err != nil {
		return nil, err
	}
	requestID, err := randomID()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(a.context(), 50*time.Second)
	defer cancel()
	response, err := client.CreateAccountCheckSession(ctx, input.AccountID, api.OpenAccountRequest{
		ClientRequestID: requestID, Kind: input.Kind,
	})
	if err != nil {
		return nil, err
	}
	session := response.Session()
	cancelSession := true
	defer func() {
		if cancelSession {
			a.cancelCloudSession(client, session.ID)
		}
	}()
	if err := validateOpenManifest(session.Manifest); err != nil {
		return nil, err
	}
	if versionLess(version.Client, session.Manifest.MinClientVersion) {
		return nil, fmt.Errorf("客户端版本过低，需要升级到 %s", session.Manifest.MinClientVersion)
	}
	// The check proof names the exact server-issued bundle. Normalization may
	// fill legacy defaults (notably captured_at), so hash the wire bundle first.
	issuedCanonical, err := json.Marshal(response.Bundle)
	if err != nil {
		return nil, err
	}
	bundle, err := credential.NormalizeAndValidate(withPrimaryOrigin(response.Bundle, session.Manifest), session.Manifest)
	response.Bundle = api.BundleV2{}
	if err != nil {
		return nil, fmt.Errorf("账号登录态不符合当前平台安全规则: %w", err)
	}
	digest := sha256.Sum256(issuedCanonical)
	egressProxy, proxyURL, err := a.openSessionEgress(client, session)
	if err != nil {
		return nil, err
	}
	defer func() {
		closeCtx, closeCancel := context.WithTimeout(context.Background(), 5*time.Second)
		_ = a.sidecar.CloseSession(closeCtx, string(session.ID))
		closeCancel()
		if egressProxy != nil {
			_ = egressProxy.Close()
		}
	}()
	_, err = a.sidecar.OpenAuthenticated(ctx, sidecar.OpenAuthenticatedParams{
		OpenParams: sidecar.OpenParams{
			SessionID: string(session.ID), Kind: session.Manifest.Kind, PlatformCode: session.Manifest.PlatformCode,
			LoginURL: session.Manifest.LoginURL, AllowedOrigins: session.Manifest.AllowedOrigins,
			AuthCookieNames: session.Manifest.AuthCookieNames, AuthCookieGroups: session.Manifest.AuthCookieGroups,
			RequiredCookieNames: session.Manifest.RequiredCookieNames, Rule: session.Manifest.LoginRule,
			ProxyURL: proxyURL, BundleSchemaVersion: session.Manifest.BundleSchemaVersion,
			RuleVersion: session.Manifest.RuleVersion,
		},
		HomeURL: session.Manifest.HomeURL, Bundle: sidecar.BundleFromAPI(bundle),
	})
	bundle = api.BundleV2{}
	if err != nil {
		return nil, fmt.Errorf("无法在本机 Chrome 验活账号: %w", err)
	}
	outcome := "inconclusive"
	checkedAt := time.Now().UTC()
	readyLoggedOutSamples := 0
	var firstLoggedOutReadyAt time.Time
	for {
		status, statusErr := a.sidecar.Status(ctx, string(session.ID))
		checkedAt = time.Now().UTC()
		if statusErr != nil {
			break
		}
		if status.LoggedIn {
			outcome = "healthy"
			break
		}
		if status.PageReady {
			if firstLoggedOutReadyAt.IsZero() {
				firstLoggedOutReadyAt = checkedAt
			}
			readyLoggedOutSamples++
			if readyLoggedOutSamples >= 5 && checkedAt.Sub(firstLoggedOutReadyAt) >= 8*time.Second {
				outcome = "expired"
				break
			}
		}
		select {
		case <-ctx.Done():
			outcome = "inconclusive"
			break
		case <-time.After(750 * time.Millisecond):
			continue
		}
		break
	}
	completeCtx, completeCancel := context.WithTimeout(a.context(), 20*time.Second)
	defer completeCancel()
	view, err := client.CompleteAccountCheckSession(completeCtx, input.AccountID, session.ID, api.CompleteLocalCheckRequest{
		Outcome: outcome, CheckedAt: checkedAt, BundleSHA256: hex.EncodeToString(digest[:]),
		RuleVersion: session.Manifest.RuleVersion,
	})
	if err != nil {
		return nil, err
	}
	cancelSession = false
	return view, nil
}

func (a *App) RenameAccount(input RenameAccountInput) (*api.AccountView, error) {
	if err := validateAccountInput(AccountInput{Kind: input.Kind, AccountID: input.AccountID}); err != nil {
		return nil, err
	}
	input.AccountName = strings.TrimSpace(input.AccountName)
	if input.AccountName == "" {
		return nil, errors.New("账号名称不能为空")
	}
	if len([]rune(input.AccountName)) > 100 {
		return nil, errors.New("账号名称不能超过 100 个字符")
	}
	client, err := a.client()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(a.context(), 30*time.Second)
	defer cancel()
	return client.RenameAccount(ctx, input.AccountID, api.RenameAccountRequest{
		Kind: input.Kind, AccountName: input.AccountName,
	})
}

func (a *App) DeleteAccount(input AccountInput) error {
	if err := validateAccountInput(input); err != nil {
		return err
	}
	if a.hasActiveAccountSession(input.AccountID) {
		return errors.New("该账号正在本地打开或重新登录，请先关闭当前会话")
	}
	client, err := a.client()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(a.context(), 30*time.Second)
	defer cancel()
	return client.DeleteAccount(ctx, input.AccountID, input.Kind)
}

func (a *App) BeginLogin(input SessionInput) (*api.LoginSession, error) {
	a.launchMu.Lock()
	defer a.launchMu.Unlock()
	if a.publishTaskActive() {
		return nil, errors.New("桌面发布任务正在使用浏览器，请先完成或停止发布")
	}
	input.Kind = strings.TrimSpace(input.Kind)
	input.PlatformCode = strings.TrimSpace(input.PlatformCode)
	input.Mode = strings.TrimSpace(input.Mode)
	if input.Kind != "selfmedia" && input.Kind != "metric" {
		return nil, errors.New("账号类型必须是 selfmedia 或 metric")
	}
	if input.PlatformCode == "" {
		return nil, errors.New("请选择平台")
	}
	if input.Mode != "create" && input.Mode != "relogin" {
		return nil, errors.New("登录模式必须是 create 或 relogin")
	}
	if input.Mode == "relogin" && input.TargetAccountID <= 0 {
		return nil, errors.New("重新登录必须选择目标账号")
	}
	browserStatus := a.currentBrowser()
	if !browserStatus.Available || strings.TrimSpace(browserStatus.ExecutablePath) == "" {
		return nil, errors.New("未检测到 Google Chrome，请先下载安装")
	}
	if err := a.sidecar.SetBrowserPath(browserStatus.ExecutablePath); err != nil {
		return nil, err
	}
	client, err := a.client()
	if err != nil {
		return nil, err
	}
	if a.hasActiveSession() {
		return nil, errors.New("一次只能打开一个本地 Chrome 会话，请先结束当前会话")
	}
	requestID, err := randomID()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(a.context(), 30*time.Second)
	defer cancel()
	session, err := client.CreateSession(ctx, api.CreateSessionRequest{
		ClientRequestID: requestID, Kind: input.Kind, PlatformCode: input.PlatformCode,
		Mode: input.Mode, TargetAccountID: input.TargetAccountID,
		ConfirmUnverifiableSubject: input.ConfirmUnverifiableSubject,
	})
	if err != nil {
		return nil, err
	}
	if err := validateManifest(session.Manifest); err != nil {
		a.cancelCloudSession(client, session.ID)
		return nil, err
	}
	if versionLess(version.Client, session.Manifest.MinClientVersion) {
		a.cancelCloudSession(client, session.ID)
		return nil, fmt.Errorf("客户端版本过低，需要升级到 %s", session.Manifest.MinClientVersion)
	}
	egressProxy, proxyURL, err := a.openSessionEgress(client, *session)
	if err != nil {
		a.cancelCloudSession(client, session.ID)
		return nil, err
	}
	openCtx, openCancel := context.WithTimeout(a.context(), 30*time.Second)
	defer openCancel()
	if _, err := a.sidecar.Open(openCtx, sidecar.OpenParams{
		SessionID: string(session.ID), Kind: session.Manifest.Kind, PlatformCode: session.Manifest.PlatformCode,
		LoginURL: session.Manifest.LoginURL, AllowedOrigins: session.Manifest.AllowedOrigins,
		AuthCookieNames: session.Manifest.AuthCookieNames, AuthCookieGroups: session.Manifest.AuthCookieGroups,
		RequiredCookieNames: session.Manifest.RequiredCookieNames,
		Rule:                session.Manifest.LoginRule,
		ProxyURL:            proxyURL,
		BundleSchemaVersion: session.Manifest.BundleSchemaVersion, RuleVersion: session.Manifest.RuleVersion,
	}); err != nil {
		if egressProxy != nil {
			_ = egressProxy.Close()
		}
		cancelCtx, cancelSession := context.WithTimeout(context.Background(), 5*time.Second)
		_ = client.CancelSession(cancelCtx, session.ID)
		cancelSession()
		return nil, fmt.Errorf("无法启动 Google Chrome 登录窗口，请确认 Chrome 已更新，且未被企业策略禁止自动化控制，然后重试: %w", err)
	}
	a.mu.Lock()
	a.runs[session.ID] = &loginRun{Session: *session, Mode: input.Mode, AccountID: input.TargetAccountID, Egress: egressProxy}
	a.mu.Unlock()
	return session, nil
}

// OpenPlatform obtains the sensitive credential bundle in native Go memory and
// immediately hands it to the sidecar. Its return type intentionally cannot
// carry cookies or storage into the WebView.
func (a *App) OpenPlatform(input AccountInput) (*OpenPlatformView, error) {
	a.launchMu.Lock()
	defer a.launchMu.Unlock()
	if a.publishTaskActive() {
		return nil, errors.New("桌面发布任务正在使用浏览器，请先完成或停止发布")
	}
	if err := validateAccountInput(input); err != nil {
		return nil, err
	}
	browserStatus := a.currentBrowser()
	if !browserStatus.Available || strings.TrimSpace(browserStatus.ExecutablePath) == "" {
		return nil, errors.New("未检测到 Google Chrome，请先下载安装")
	}
	if err := a.sidecar.SetBrowserPath(browserStatus.ExecutablePath); err != nil {
		return nil, err
	}
	if a.hasActiveSession() {
		return nil, errors.New("一次只能打开一个本地 Chrome 会话，请先结束当前会话")
	}
	client, err := a.client()
	if err != nil {
		return nil, err
	}
	requestID, err := randomID()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(a.context(), 30*time.Second)
	defer cancel()
	response, err := client.OpenAccount(ctx, input.AccountID, api.OpenAccountRequest{
		ClientRequestID: requestID, Kind: input.Kind,
	})
	if err != nil {
		return nil, err
	}
	session := response.Session()
	if err := validateOpenManifest(session.Manifest); err != nil {
		a.cancelCloudSession(client, session.ID)
		return nil, err
	}
	if versionLess(version.Client, session.Manifest.MinClientVersion) {
		a.cancelCloudSession(client, session.ID)
		return nil, fmt.Errorf("客户端版本过低，需要升级到 %s", session.Manifest.MinClientVersion)
	}
	bundle, err := credential.NormalizeAndValidate(withPrimaryOrigin(response.Bundle, session.Manifest), session.Manifest)
	// Drop the response's bundle reference before any safe metadata is returned.
	response.Bundle = api.BundleV2{}
	if err != nil {
		a.cancelCloudSession(client, session.ID)
		return nil, fmt.Errorf("已保存登录态不符合当前平台安全规则: %w", err)
	}
	egressProxy, proxyURL, err := a.openSessionEgress(client, session)
	if err != nil {
		a.cancelCloudSession(client, session.ID)
		return nil, err
	}
	openCtx, openCancel := context.WithTimeout(a.context(), 30*time.Second)
	defer openCancel()
	_, err = a.sidecar.OpenAuthenticated(openCtx, sidecar.OpenAuthenticatedParams{
		OpenParams: sidecar.OpenParams{
			SessionID: string(session.ID), Kind: session.Manifest.Kind, PlatformCode: session.Manifest.PlatformCode,
			LoginURL: session.Manifest.LoginURL, AllowedOrigins: session.Manifest.AllowedOrigins,
			AuthCookieNames: session.Manifest.AuthCookieNames, AuthCookieGroups: session.Manifest.AuthCookieGroups,
			RequiredCookieNames: session.Manifest.RequiredCookieNames,
			Rule:                session.Manifest.LoginRule,
			ProxyURL:            proxyURL,
			BundleSchemaVersion: session.Manifest.BundleSchemaVersion, RuleVersion: session.Manifest.RuleVersion,
		},
		HomeURL: session.Manifest.HomeURL,
		Bundle:  sidecar.BundleFromAPI(bundle),
	})
	// Minimise lifetime of the additional native copy after the sidecar request.
	bundle = api.BundleV2{}
	if err != nil {
		if egressProxy != nil {
			_ = egressProxy.Close()
		}
		a.cancelCloudSession(client, session.ID)
		return nil, fmt.Errorf("无法打开已登录的平台窗口，请确认 Chrome 已更新，且未被企业策略禁止自动化控制，然后重试: %w", err)
	}
	a.mu.Lock()
	a.runs[session.ID] = &loginRun{Session: session, Mode: "open", AccountID: input.AccountID, Egress: egressProxy}
	a.mu.Unlock()
	return &OpenPlatformView{
		ID: session.ID, Status: session.Status, ExpiresAt: session.ExpiresAt,
		Manifest: session.Manifest, AccountID: input.AccountID, Mode: "open",
	}, nil
}

func (a *App) currentBrowser() browser.Status {
	detect := a.detectBrowser
	if detect == nil {
		detect = browser.Detect
	}
	return detect()
}

func (a *App) openSessionEgress(client *api.Client, session api.LoginSession) (io.Closer, string, error) {
	if a.startEgress != nil {
		return a.startEgress(client, session)
	}
	return a.startSessionEgress(client, session)
}

// startSessionEgress always creates an allowlisted loopback proxy whose upstream
// uses the desktop's own network. Legacy direct/proxy route values are accepted
// only so 0.2.101 can roll out before the server starts returning mode=local;
// they no longer cause the client to request an egress token.
func (a *App) startSessionEgress(client *api.Client, session api.LoginSession) (*egress.Proxy, string, error) {
	_ = client
	route := session.NetworkRoute
	if err := validateSessionNetworkRoute(route); err != nil {
		return nil, "", err
	}
	return a.startDirectOnlyEgress(session)
}

func (a *App) startDirectOnlyEgress(session api.LoginSession) (*egress.Proxy, string, error) {
	proxy, err := egress.Start(a.context(), egress.Config{
		SessionID: string(session.ID), ExpiresAt: session.ExpiresAt,
		AllowedOrigins: session.Manifest.AllowedOrigins, DirectOnly: true,
	})
	if err != nil {
		return nil, "", fmt.Errorf("启动本地安全网络代理失败: %w", err)
	}
	return proxy, proxy.URL(), nil
}

func validateSessionNetworkRoute(route api.NetworkRoute) error {
	if route.Status != "ready" {
		return errors.New("本机网络尚未就绪")
	}
	if route.Mode != "local" && route.Mode != "direct" && route.Mode != "proxy" {
		return errors.New("本机网络模式无效")
	}
	return nil
}

func (a *App) PollSession(id string) (*SessionProgress, error) {
	// The UI polls on a timer and also polls immediately after manual confirm.
	// Serialise those calls so one poll cannot close the sidecar session after a
	// successful upload while another in-flight poll is still querying it.
	a.sessionMu.Lock()
	defer a.sessionMu.Unlock()

	client, run, err := a.session(api.ID(id))
	if errors.Is(err, errLocalRunMissing) {
		// A previous poll already reached a terminal state and removed the local
		// run. Report the server status instead of a confusing local error.
		return a.finishedSessionProgress(api.ID(id))
	}
	if err != nil {
		if invalidDeviceToken(err) {
			a.mu.Lock()
			current := a.runs[api.ID(id)]
			var pending loginRun
			if current != nil {
				pending = *current
			}
			a.mu.Unlock()
			return nil, loginPollingAuthError(pending)
		}
		return nil, err
	}
	ctx, cancel := context.WithTimeout(a.context(), 20*time.Second)
	defer cancel()
	serverStatus, err := client.SessionStatus(ctx, run.Session.ID)
	if invalidDeviceToken(err) {
		// A concurrent device refresh can invalidate an in-flight status GET.
		// Reacquire the current client and repeat only this read-only request.
		// Never replay credential uploads, confirmation or cancellation here.
		currentClient, _, currentErr := a.session(run.Session.ID)
		if currentErr != nil {
			return nil, loginPollingAuthError(run)
		}
		retryCtx, retryCancel := context.WithTimeout(a.context(), 20*time.Second)
		defer retryCancel()
		serverStatus, err = currentClient.SessionStatus(retryCtx, run.Session.ID)
		ctx = retryCtx
		if invalidDeviceToken(err) {
			return nil, loginPollingAuthError(run)
		}
		client = currentClient
	}
	if err != nil {
		return nil, err
	}
	if run.UploadAttempted && !run.Uploaded {
		if reconciled, ok := a.applyReconciledUploadStatus(run, *serverStatus); ok {
			if !retainSohuLoginWindow(run) {
				a.closeUploadedLocalContext(run.Session.ID)
			}
			if terminalStatus(serverStatus.Status) {
				if serverStatus.Status == "success" || !retainSohuLoginWindow(run) {
					a.closeUploadedLocalContext(run.Session.ID)
					a.closeLocalSession(run.Session.ID)
				}
			}
			return reconciled, nil
		}
		if a.uploadIsUncertain(run.Session.ID) {
			return nil, errors.New("上次登录态上传结果尚未确认，请稍后重试")
		}
		run.UploadUncertain = false
	}
	if terminalStatus(serverStatus.Status) {
		if serverStatus.Status == "success" || !retainSohuLoginWindow(run) {
			closeCtx, closeCancel := context.WithTimeout(context.Background(), 5*time.Second)
			_ = a.sidecar.CloseSession(closeCtx, string(run.Session.ID))
			closeCancel()
			a.closeLocalSession(run.Session.ID)
		}
		progress := &SessionProgress{Server: *serverStatus, Uploaded: run.Uploaded}
		if retained, ok := uploadedSessionProgress(*serverStatus, run); ok {
			progress = retained
		}
		if run.LocalLost {
			progress.Local = localSessionLostStatus(run.Session.ID)
		}
		return progress, nil
	}
	if run.LocalLost {
		return a.finishLostSession(client, run, *serverStatus), nil
	}
	// Most platforms close the local browser after upload. Sohu keeps it until
	// the server accepts the locally validated candidate so a rejected candidate
	// can be inspected without reopening a new login session. Neither path
	// re-collects credentials here.
	if progress, ok := uploadedSessionProgress(*serverStatus, run); ok {
		return progress, nil
	}
	localStatus, err := a.sidecar.Status(ctx, string(run.Session.ID))
	if err != nil {
		if sidecar.IsSessionLost(err) {
			a.markLocalSessionLost(run.Session.ID)
			return a.finishLostSession(client, run, *serverStatus), nil
		}
		return nil, err
	}
	if localSessionTerminal(localStatus.Status) && !run.Uploaded {
		a.markLocalSessionLost(run.Session.ID)
		progress := a.finishLostSession(client, run, *serverStatus)
		if run.Mode == "open" && strings.EqualFold(localStatus.Status, "failed") {
			message := localOpenFailureMessage(localStatus.Note)
			progress.Server.Status = "failed"
			progress.Server.ErrorCode = "local_open_failed"
			progress.Server.ErrorMessage = message
			progress.Local.Phase = "平台未能打开"
			progress.Local.Note = message
		}
		return progress, nil
	}
	progress := &SessionProgress{Server: *serverStatus, Local: *localStatus, Uploaded: run.Uploaded}
	// An authenticated open session is user-controlled. Never collect or upload
	// it from a timer; only the explicit SaveOpenSession action may do that.
	if run.Mode == "open" {
		return progress, nil
	}
	if !localStatus.LoggedIn || run.Uploaded {
		return progress, nil
	}
	a.mu.Lock()
	current := a.runs[run.Session.ID]
	if current == nil || current.Uploading || current.Uploaded {
		a.mu.Unlock()
		return progress, nil
	}
	current.Uploading = true
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		if current := a.runs[run.Session.ID]; current != nil {
			current.Uploading = false
		}
		a.mu.Unlock()
	}()
	collected, err := a.sidecar.Collect(ctx, string(run.Session.ID))
	if err != nil {
		if sidecar.IsSessionLost(err) {
			a.markLocalSessionLost(run.Session.ID)
			return a.finishLostSession(client, run, *serverStatus), nil
		}
		return nil, err
	}
	if !collected.Complete {
		if toutiaoSubjectMissing(run.Session.Manifest.PlatformCode, collected.Missing) {
			progress.Local.Note = "请在头条号打开作品管理或草稿箱，确认当前账号后再继续"
		} else if len(collected.Missing) > 0 {
			progress.Local.Note = "尚未检测到平台登录凭据，请保持 Chrome 窗口打开，完成登录后再确认"
		}
		return progress, nil
	}
	bundle, err := credential.NormalizeAndValidate(withPrimaryOrigin(collected.Bundle.API(), run.Session.Manifest), run.Session.Manifest)
	if err != nil {
		return nil, err
	}
	localValidation, err := buildLocalValidation(bundle, run.Session.Manifest, collected)
	if err != nil {
		return nil, err
	}
	a.markUploadAttempted(run.Session.ID)
	run.UploadAttempted = true
	uploadStatus, err := client.UploadCredentials(ctx, run.Session.ID, api.UploadCredentialsRequest{
		Bundle: bundle, PlatformSubject: strings.TrimSpace(collected.PlatformSubject), LocalValidation: localValidation,
	})
	if err != nil {
		if reconciled, ok := a.reconcileUploadStatus(client, run); ok {
			if !retainSohuLoginWindow(run) {
				a.closeUploadedLocalContext(run.Session.ID)
			}
			return reconciled, nil
		}
		return nil, err
	}
	a.mu.Lock()
	if current := a.runs[run.Session.ID]; current != nil {
		current.UploadUncertain = false
		current.Uploaded = true
		progress.Uploaded = true
	}
	a.mu.Unlock()
	progress.Server = *uploadStatus
	if !retainSohuLoginWindow(run) {
		a.closeUploadedLocalContext(run.Session.ID)
	}
	return progress, nil
}

// SaveOpenSession is the only path that collects an authenticated local open
// session. Upload succeeds before the local context is destroyed; on failure
// the Chrome window remains available for a user retry.
func (a *App) SaveOpenSession(id string) (*SessionProgress, error) {
	a.sessionMu.Lock()
	defer a.sessionMu.Unlock()

	client, run, err := a.session(api.ID(strings.TrimSpace(id)))
	if errors.Is(err, errLocalRunMissing) {
		return a.finishedSessionProgress(api.ID(strings.TrimSpace(id)))
	}
	if err != nil {
		return nil, err
	}
	if run.Mode != "open" {
		return nil, errors.New("当前会话不是平台打开会话")
	}
	if run.Uploaded {
		ctx, cancel := context.WithTimeout(a.context(), 20*time.Second)
		defer cancel()
		serverStatus, err := client.SessionStatus(ctx, run.Session.ID)
		if err != nil {
			return nil, err
		}
		progress, _ := uploadedSessionProgress(*serverStatus, run)
		return progress, nil
	}
	if run.UploadUncertain {
		if reconciled, ok := a.reconcileUploadStatus(client, run); ok {
			a.closeUploadedLocalContext(run.Session.ID)
			return reconciled, nil
		}
		if a.uploadIsUncertain(run.Session.ID) {
			return nil, errors.New("上次登录态上传结果尚未确认，请稍后重试")
		}
		run.UploadUncertain = false
	}

	ctx, cancel := context.WithTimeout(a.context(), 30*time.Second)
	defer cancel()
	collected, err := a.sidecar.Collect(ctx, string(run.Session.ID))
	if err != nil {
		if sidecar.IsSessionLost(err) {
			a.markLocalSessionLost(run.Session.ID)
			server := api.SessionStatus{ID: run.Session.ID, Status: "waiting_credentials", ExpiresAt: run.Session.ExpiresAt}
			return a.finishLostSession(client, run, server), nil
		}
		return nil, err
	}
	if !collected.Complete {
		if toutiaoSubjectMissing(run.Session.Manifest.PlatformCode, collected.Missing) {
			return nil, errors.New("头条账号身份未核清，请在 Chrome 中打开作品管理或草稿箱后重试")
		}
		if len(collected.Missing) > 0 {
			return nil, errors.New("当前页面尚未检测到完整登录态，请在 Chrome 中完成登录后重试")
		}
		return nil, errors.New("当前页面没有可保存的登录态")
	}
	bundle, err := credential.NormalizeAndValidate(withPrimaryOrigin(collected.Bundle.API(), run.Session.Manifest), run.Session.Manifest)
	if err != nil {
		return nil, err
	}
	localValidation, err := buildLocalValidation(bundle, run.Session.Manifest, collected)
	if err != nil {
		return nil, err
	}
	a.markUploadAttempted(run.Session.ID)
	run.UploadAttempted = true
	uploadStatus, err := client.UploadCredentials(ctx, run.Session.ID, api.UploadCredentialsRequest{
		Bundle: bundle, PlatformSubject: strings.TrimSpace(collected.PlatformSubject), LocalValidation: localValidation,
	})
	if err != nil {
		if reconciled, ok := a.reconcileUploadStatus(client, run); ok {
			a.closeUploadedLocalContext(run.Session.ID)
			return reconciled, nil
		}
		return nil, err
	}
	a.mu.Lock()
	if current := a.runs[run.Session.ID]; current != nil {
		current.UploadUncertain = false
		current.Uploaded = true
		run.Uploaded = true
	}
	a.mu.Unlock()
	a.closeUploadedLocalContext(run.Session.ID)
	progress, _ := uploadedSessionProgress(*uploadStatus, run)
	return progress, nil
}

func buildLocalValidation(bundle api.BundleV2, manifest api.PlatformManifest, collected *sidecar.CollectResult) (api.LocalValidation, error) {
	if collected == nil || !collected.LoggedIn || collected.CheckedAt.IsZero() {
		return api.LocalValidation{}, errors.New("本机 Chrome 未完成登录态前后稳定验活")
	}
	if strings.TrimSpace(bundle.RuleVersion) == "" || bundle.RuleVersion != manifest.RuleVersion {
		return api.LocalValidation{}, errors.New("本机登录规则版本已变化，请重新打开登录窗口")
	}
	canonical, err := json.Marshal(bundle)
	if err != nil {
		return api.LocalValidation{}, err
	}
	digest := sha256.Sum256(canonical)
	return api.LocalValidation{
		LoggedIn: true, CheckedAt: collected.CheckedAt.UTC(), BundleSHA256: hex.EncodeToString(digest[:]),
		RuleVersion: manifest.RuleVersion, AccountName: strings.TrimSpace(collected.AccountName),
	}, nil
}

func (a *App) markUploadAttempted(id api.ID) {
	a.mu.Lock()
	if current := a.runs[id]; current != nil {
		current.UploadAttempted = true
		current.UploadUncertain = true
	}
	a.mu.Unlock()
}

func (a *App) reconcileUploadStatus(client *api.Client, run loginRun) (*SessionProgress, bool) {
	if client == nil {
		return nil, false
	}
	statusCtx, cancel := context.WithTimeout(a.context(), 20*time.Second)
	status, err := client.SessionStatus(statusCtx, run.Session.ID)
	cancel()
	if err != nil || status == nil {
		return nil, false
	}
	return a.applyReconciledUploadStatus(run, *status)
}

func (a *App) applyReconciledUploadStatus(run loginRun, status api.SessionStatus) (*SessionProgress, bool) {
	if strings.EqualFold(strings.TrimSpace(status.Status), "waiting_credentials") {
		// The upload request can still be executing while a concurrent status GET
		// observes the older state. Never clear uncertainty from this snapshot.
		return nil, false
	}
	if !serverObservedCredentialUpload(status.Status) {
		return nil, false
	}
	a.mu.Lock()
	if current := a.runs[run.Session.ID]; current != nil {
		current.UploadAttempted = true
		current.UploadUncertain = false
		current.Uploaded = true
	}
	a.mu.Unlock()
	run.UploadAttempted = true
	run.UploadUncertain = false
	run.Uploaded = true
	progress, _ := uploadedSessionProgress(status, run)
	return progress, true
}

func (a *App) uploadIsUncertain(id api.ID) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	current := a.runs[id]
	return current != nil && current.UploadUncertain
}

func serverObservedCredentialUpload(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "uploaded", "validating", "confirmation_required", "success", "failed", "action_required", "expired", "cancelled", "rejected", "conflict":
		return true
	default:
		return false
	}
}

func (a *App) closeUploadedLocalContext(id api.ID) {
	closeCtx, closeCancel := context.WithTimeout(context.Background(), 5*time.Second)
	_ = a.sidecar.CloseSession(closeCtx, string(id))
	closeCancel()
	a.closeRunEgress(id)
}

func retainSohuLoginWindow(run loginRun) bool {
	return run.Mode != "open" && run.Session.Manifest.Kind == "selfmedia" &&
		strings.EqualFold(strings.TrimSpace(run.Session.Manifest.PlatformCode), "sohu")
}

func uploadedSessionProgress(server api.SessionStatus, run loginRun) (*SessionProgress, bool) {
	if !run.Uploaded {
		return nil, false
	}
	phase := "已完成本机验活，正在保存登录态"
	if run.Mode == "open" {
		phase = "已通过本机验活并关闭平台窗口，正在保存"
	} else if retainSohuLoginWindow(run) {
		phase = "登录态已通过本机验活，搜狐窗口保留至保存成功"
		if server.Status == "success" {
			phase = "登录态已保存，搜狐窗口已关闭"
		} else if terminalStatus(server.Status) {
			phase = "服务端未保存登录态，搜狐窗口仍保留供排查"
		}
	}
	return &SessionProgress{
		Server: server,
		Local: sidecar.Status{
			SessionID: string(run.Session.ID),
			Status:    "completed",
			Phase:     phase,
			LoggedIn:  true,
		},
		Uploaded: true,
	}, true
}

func localSessionLostStatus(id api.ID) sidecar.Status {
	return sidecar.Status{
		SessionID: string(id),
		Status:    "failed",
		Phase:     "本地登录窗口已退出",
		Note:      localSessionLostMessage,
	}
}

func localSessionLostProgress(server api.SessionStatus, run loginRun) *SessionProgress {
	message := localSessionLostMessage
	if run.Mode == "open" {
		message = localOpenSessionLostMessage
	}
	server.Status = "cancelled"
	server.ErrorCode = "local_session_lost"
	server.ErrorMessage = message
	local := localSessionLostStatus(run.Session.ID)
	local.Note = message
	if run.Mode == "open" {
		local.Phase = "平台窗口已关闭"
	}
	return &SessionProgress{
		Server:   server,
		Local:    local,
		Uploaded: run.Uploaded,
	}
}

func localOpenFailureMessage(note string) string {
	switch strings.TrimSpace(note) {
	case "本机 Chrome 启动失败，请检查 Chrome 安装和系统权限",
		"恢复平台登录态失败，请重新登录该账号",
		"本机网络无法打开平台首页，请检查本机网络或代理设置后重试":
		return note
	default:
		return "本机 Chrome 未能打开平台，请检查本机网络与浏览器后重试"
	}
}

func (a *App) markLocalSessionLost(id api.ID) {
	a.mu.Lock()
	if current := a.runs[id]; current != nil {
		current.LocalLost = true
	}
	a.mu.Unlock()
}

func (a *App) finishLostSession(client *api.Client, run loginRun, server api.SessionStatus) *SessionProgress {
	// Cancelling is best-effort only when no upload was attempted. An interrupted
	// upload may already be durable even though its response never reached here.
	if !run.UploadAttempted && !run.UploadUncertain {
		cancelCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_ = client.CancelSession(cancelCtx, run.Session.ID)
		cancel()
	}
	a.closeLocalSession(run.Session.ID)
	return localSessionLostProgress(server, run)
}

func (a *App) ConfirmLogin(id string) error {
	a.sessionMu.Lock()
	defer a.sessionMu.Unlock()

	sessionID := api.ID(strings.TrimSpace(id))
	a.mu.Lock()
	run := a.runs[sessionID]
	if run == nil {
		a.mu.Unlock()
		// A terminal PollSession removes the local run. A confirm click that was
		// already queued behind that poll is still a successful acknowledgement.
		return nil
	}
	// PollSession may have already detected the login, uploaded the bundle and
	// closed the local browser session while the server-side commit is running.
	// Confirm is a user acknowledgement, so repeating it after that point must
	// be idempotent instead of forwarding to the now-closed sidecar session.
	if run.Uploaded {
		a.mu.Unlock()
		return nil
	}
	localSessionID := string(run.Session.ID)
	a.mu.Unlock()

	ctx, cancel := context.WithTimeout(a.context(), 10*time.Second)
	defer cancel()
	_, err := a.sidecar.Confirm(ctx, localSessionID)
	if err == nil {
		return nil
	}

	// CloseSession happens after Uploaded is committed under a.mu. Re-check on
	// error to cover the narrow upload/confirm race without matching error text.
	a.mu.Lock()
	current := a.runs[sessionID]
	finishedLocally := current == nil || current.Uploaded
	a.mu.Unlock()
	if finishedLocally {
		return nil
	}
	if sidecar.IsSessionLost(err) {
		// Keep the run until the immediate PollSession call can return a terminal,
		// user-friendly state. This avoids forwarding the old session id to a new,
		// empty sidecar process and prevents a raw `not_found` from reaching the UI.
		a.markLocalSessionLost(sessionID)
		a.mu.Lock()
		current = a.runs[sessionID]
		if current == nil || current.Uploaded {
			a.mu.Unlock()
			return nil
		}
		latest := *current
		a.mu.Unlock()

		client, clientErr := a.client()
		if latest.UploadAttempted || latest.UploadUncertain {
			// A failed RPC response does not prove that the credential upload failed.
			// Reconcile with the server before performing the destructive cancellation.
			if clientErr != nil {
				return errors.New(uncertainUploadPreservedMessage)
			}
			statusCtx, statusCancel := context.WithTimeout(a.context(), 20*time.Second)
			status, statusErr := client.SessionStatus(statusCtx, sessionID)
			statusCancel()
			if statusErr != nil || status == nil {
				return errors.New(uncertainUploadPreservedMessage)
			}
			if strings.EqualFold(strings.TrimSpace(status.Status), "waiting_credentials") {
				// The upload request may still be executing while this GET observes the
				// older state. Once an upload was attempted, only an explicit user cancel
				// or server expiry may destroy the session.
				return errors.New(uncertainUploadPreservedMessage)
			}
			if _, reconciled := a.applyReconciledUploadStatus(latest, *status); reconciled {
				a.closeRunEgress(sessionID)
				return nil
			}
			return errors.New(uncertainUploadPreservedMessage)
		}
		if clientErr == nil {
			cancelCtx, cancelSession := context.WithTimeout(context.Background(), 5*time.Second)
			_ = client.CancelSession(cancelCtx, sessionID)
			cancelSession()
		}
		return nil
	}
	return err
}

// ConfirmCandidate explicitly commits an uploaded, locally validated candidate
// that still requires human identity confirmation. It does not depend on a
// live browser and remains retryable when the first response is lost after the
// server commits.
func (a *App) ConfirmCandidate(id string) (*SessionProgress, error) {
	a.sessionMu.Lock()
	defer a.sessionMu.Unlock()

	sessionID := api.ID(strings.TrimSpace(id))
	if sessionID == "" {
		return nil, errors.New("登录会话 ID 不能为空")
	}
	client, err := a.client()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(a.context(), 30*time.Second)
	status, err := client.ConfirmCandidate(ctx, sessionID)
	cancel()
	if err != nil {
		statusCtx, statusCancel := context.WithTimeout(a.context(), 20*time.Second)
		recovered, statusErr := client.SessionStatus(statusCtx, sessionID)
		statusCancel()
		if statusErr == nil && recovered != nil && terminalStatus(recovered.Status) {
			return a.confirmedSessionProgress(sessionID, *recovered), nil
		}
		return nil, err
	}
	return a.confirmedSessionProgress(sessionID, *status), nil
}

func (a *App) confirmedSessionProgress(sessionID api.ID, status api.SessionStatus) *SessionProgress {
	a.mu.Lock()
	current := a.runs[sessionID]
	run := loginRun{Session: api.LoginSession{ID: sessionID, ExpiresAt: status.ExpiresAt}, UploadAttempted: true, Uploaded: true}
	if current != nil {
		run = *current
	}
	a.mu.Unlock()
	progress, _ := uploadedSessionProgress(status, run)
	if terminalStatus(status.Status) {
		if status.Status == "success" || !retainSohuLoginWindow(run) {
			if retainSohuLoginWindow(run) {
				a.closeUploadedLocalContext(sessionID)
			}
			a.closeLocalSession(sessionID)
		}
	}
	return progress
}

func (a *App) CancelLogin(id string) error {
	a.sessionMu.Lock()
	defer a.sessionMu.Unlock()

	client, run, err := a.session(api.ID(id))
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(a.context(), 10*time.Second)
	defer cancel()
	var localErr error
	if !run.Uploaded {
		localErr = a.sidecar.CloseSession(ctx, string(run.Session.ID))
	}
	serverErr := client.CancelSession(ctx, run.Session.ID)
	a.closeLocalSession(run.Session.ID)
	return errors.Join(localErr, serverErr)
}

func (a *App) Logout() error {
	a.launchMu.Lock()
	defer a.launchMu.Unlock()
	a.clearMetricMonitor()
	a.stopPublishCoordinator()
	a.cancelAllSessions()
	// Refresh an expired access token when possible so an explicit logout still
	// revokes the server-side device instead of only deleting local state.
	client, _ := a.client()
	if client != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_ = client.RevokeCurrentDevice(ctx)
		cancel()
	}
	a.auth.Clear()
	a.mu.Lock()
	a.api = nil
	a.origin = nil
	a.mu.Unlock()
	return auth.DeleteRefresh(a.store)
}

func (a *App) Quit() {
	a.launchMu.Lock()
	a.clearMetricMonitor()
	a.stopPublishCoordinator()
	a.cancelAllSessions()
	a.shutdownLocal()
	a.cleanupPublishAssets()
	a.mu.Lock()
	ctx := a.ctx
	a.mu.Unlock()
	a.launchMu.Unlock()
	if ctx != nil {
		wailsruntime.Quit(ctx)
	}
}

func (a *App) StartMetricMonitor() (MetricMonitorState, error) {
	a.launchMu.Lock()
	defer a.launchMu.Unlock()
	state := a.GetMetricMonitorState()
	if state.Running {
		return state, nil
	}
	client, err := a.client()
	if err != nil {
		return state, err
	}
	worker, ok := a.sidecar.(metricSidecar)
	if !ok {
		return state, errors.New("当前浏览器助手不支持桌面监测")
	}
	chrome := a.currentBrowser()
	if !chrome.Available {
		return state, errors.New("请安装或更新 Google Chrome")
	}
	if err := worker.SetBrowserPath(chrome.ExecutablePath); err != nil {
		return state, err
	}
	ctx, cancel := context.WithCancel(a.context())
	monitor := newMetricCoordinator(a, client, worker, cancel)
	a.mu.Lock()
	a.metric = monitor
	a.mu.Unlock()
	go monitor.run(ctx)
	return monitor.snapshot(), nil
}

func (a *App) StopMetricMonitor() (MetricMonitorState, error) {
	a.launchMu.Lock()
	defer a.launchMu.Unlock()
	return a.stopMetricMonitor()
}

func (a *App) GetMetricMonitorState() MetricMonitorState {
	a.mu.Lock()
	monitor := a.metric
	a.mu.Unlock()
	return monitor.snapshot()
}

func (a *App) PublishAgentStatus() PublishAgentView {
	a.mu.Lock()
	coordinator := a.publisher
	a.mu.Unlock()
	if coordinator == nil {
		return PublishAgentView{Status: "idle", ControlMode: "agent", UpdatedAt: time.Now()}
	}
	return coordinator.View()
}

func (a *App) publishTaskActive() bool {
	a.mu.Lock()
	coordinator := a.publisher
	a.mu.Unlock()
	return coordinator != nil && coordinator.View().Active
}

func (a *App) PausePublishAgent() error {
	a.mu.Lock()
	coordinator := a.publisher
	a.mu.Unlock()
	if coordinator == nil {
		return errors.New("桌面发布主 Agent 尚未启动")
	}
	return coordinator.PauseActive()
}

func (a *App) StartPublishBatch() error {
	if !regularPublishingEnabled {
		return errors.New("验收模拟包已关闭正式发布队列")
	}
	a.mu.Lock()
	coordinator := a.publisher
	a.mu.Unlock()
	if coordinator == nil {
		return errors.New("桌面发布主 Agent 尚未启动")
	}
	return coordinator.StartBatch()
}

func (a *App) StopPublishBatch() error {
	a.mu.Lock()
	coordinator := a.publisher
	a.mu.Unlock()
	if coordinator == nil {
		return errors.New("桌面发布主 Agent 尚未启动")
	}
	return coordinator.StopBatch()
}

func (a *App) ResumePublishAgent() error {
	a.mu.Lock()
	coordinator := a.publisher
	a.mu.Unlock()
	if coordinator == nil {
		return errors.New("桌面发布主 Agent 尚未启动")
	}
	return coordinator.ResumeActive()
}

func (a *App) CancelPublishAgent() error {
	a.mu.Lock()
	coordinator := a.publisher
	a.mu.Unlock()
	if coordinator == nil {
		return errors.New("桌面发布主 Agent 尚未启动")
	}
	return coordinator.CancelActive()
}

func (a *App) startPublishCoordinator() {
	a.mu.Lock()
	coordinator := a.publisher
	if coordinator == nil {
		coordinator = newPublishCoordinator(a)
		a.publisher = coordinator
	}
	a.mu.Unlock()
	if coordinator != nil && regularPublishingEnabled {
		coordinator.Start(a.context())
	}
}

func (a *App) stopPublishCoordinator() {
	a.mu.Lock()
	coordinator := a.publisher
	a.mu.Unlock()
	if coordinator != nil {
		coordinator.Stop()
	}
}

func (a *App) cancelAllSessions() {
	a.sessionMu.Lock()
	defer a.sessionMu.Unlock()

	a.mu.Lock()
	client := a.api
	runs := make([]loginRun, 0, len(a.runs))
	for _, run := range a.runs {
		if run != nil {
			runs = append(runs, *run)
		}
	}
	a.mu.Unlock()
	for _, run := range runs {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		if !run.Uploaded && !run.UploadAttempted && !run.UploadUncertain {
			_ = a.sidecar.CloseSession(ctx, string(run.Session.ID))
			if client != nil {
				_ = client.CancelSession(ctx, run.Session.ID)
			}
		}
		cancel()
		a.closeLocalSession(run.Session.ID)
	}
}

func (a *App) shutdownLocal() {
	a.mu.Lock()
	runs := a.runs
	a.runs = make(map[api.ID]*loginRun)
	a.mu.Unlock()
	for _, run := range runs {
		if run != nil && run.Egress != nil {
			_ = run.Egress.Close()
		}
	}
	_ = a.sidecar.Close()
}

func (a *App) cleanupPublishAssets() {
	root, err := publishAssetRoot()
	if err == nil {
		_ = cleanupAllPublishAssetDirs(root)
	}
}

func (a *App) client() (*api.Client, error) {
	// Read the client only after refresh/restore has finished. Returning an
	// earlier pointer after a concurrent Restore would send the revoked token.
	a.refreshMu.Lock()
	defer a.refreshMu.Unlock()
	a.mu.Lock()
	client := a.api
	base := a.origin
	a.mu.Unlock()
	if client == nil || base == nil {
		return nil, errors.New("请先登录企业账号")
	}
	if a.auth.AccessToken() != "" {
		return client, nil
	}
	deviceIdentity, err := a.deviceIdentity()
	if err != nil {
		return nil, err
	}
	stored, err := auth.LoadRefresh(a.store)
	if err != nil || stored.Origin != base.String() {
		return nil, errors.New("设备会话已失效，请重新登录企业账号")
	}
	ctx, cancel := context.WithTimeout(a.context(), 30*time.Second)
	defer cancel()
	response, err := client.Refresh(ctx, api.RefreshRequest{DeviceID: stored.DeviceID, RefreshToken: stored.RefreshToken})
	if err != nil {
		return nil, err
	}
	if response.AccessToken == "" {
		return nil, errors.New("企业服务未返回 access token")
	}
	refreshToken, refreshExpiry := stored.RefreshToken, stored.RefreshExpiresAt
	if response.RefreshToken != "" {
		refreshToken, refreshExpiry = response.RefreshToken, response.RefreshExpiresAt
	}
	deviceID := response.DeviceID
	if deviceID == "" {
		deviceID = stored.DeviceID
	}
	user := response.User
	if user.ID == 0 {
		user, _, _ = a.auth.Snapshot()
	}
	if err := auth.SaveRefresh(a.store, auth.PersistedRefresh{
		Origin: base.String(), DeviceID: deviceID, RefreshToken: refreshToken, RefreshExpiresAt: refreshExpiry,
	}); err != nil {
		return nil, err
	}
	client.SetAccessToken(response.AccessToken)
	client.SetDeviceIdentity(deviceID, deviceIdentity.Signer())
	a.auth.Set(response.AccessToken, response.AccessExpiresAt, user, deviceID)
	return client, nil
}

func invalidDeviceToken(err error) bool {
	var response *api.ResponseError
	return errors.As(err, &response) && response.StatusCode == 401 && response.Code == "invalid_device_token"
}

func loginPollingAuthError(run loginRun) error {
	if run.UploadAttempted || run.UploadUncertain {
		return errors.New("设备认证已变化，当前登录会话的上传结果尚未确认；已停止自动检测。请先核对企业端会话状态，不要再次上传或取消候选登录态")
	}
	return errors.New("设备认证已变化，当前登录会话未上传且已停止自动检测；请取消本次会话并重新登录企业账号后再开始，不要重复保存平台登录态")
}

func (a *App) session(id api.ID) (*api.Client, loginRun, error) {
	client, err := a.client()
	if err != nil {
		return nil, loginRun{}, err
	}
	a.mu.Lock()
	run := a.runs[id]
	a.mu.Unlock()
	if run == nil {
		return nil, loginRun{}, errLocalRunMissing
	}
	return client, *run, nil
}

var errLocalRunMissing = errors.New("登录会话不存在")

// finishedSessionProgress reports a session whose local run was already
// cleaned up (normally after the server reached a terminal state). It is
// read-only: it never re-collects or re-uploads credentials.
func (a *App) finishedSessionProgress(id api.ID) (*SessionProgress, error) {
	client, err := a.client()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(a.context(), 20*time.Second)
	defer cancel()
	status, err := client.SessionStatus(ctx, id)
	if err != nil {
		return nil, err
	}
	if !terminalStatus(status.Status) {
		return nil, errLocalRunMissing
	}
	run := loginRun{Session: api.LoginSession{ID: id, ExpiresAt: status.ExpiresAt}, Mode: "open", UploadAttempted: true, Uploaded: serverObservedCredentialUpload(status.Status)}
	if progress, ok := uploadedSessionProgress(*status, run); ok {
		if status.Status == "success" {
			progress.Local.Phase = "登录态已保存"
		}
		return progress, nil
	}
	return &SessionProgress{Server: *status}, nil
}

func (a *App) closeLocalSession(id api.ID) {
	a.mu.Lock()
	run := a.runs[id]
	delete(a.runs, id)
	a.mu.Unlock()
	if run != nil && run.Egress != nil {
		_ = run.Egress.Close()
	}
}

func (a *App) closeRunEgress(id api.ID) {
	a.mu.Lock()
	var closer io.Closer
	if run := a.runs[id]; run != nil {
		closer = run.Egress
		run.Egress = nil
	}
	a.mu.Unlock()
	if closer != nil {
		_ = closer.Close()
	}
}

func (a *App) hasActiveSession() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.runs) > 0
}

func (a *App) hasActiveAccountSession(accountID int64) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, run := range a.runs {
		if run != nil && run.AccountID == accountID {
			return true
		}
	}
	return false
}

func (a *App) cancelCloudSession(client *api.Client, id api.ID) {
	if client == nil || id == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	_ = client.CancelSession(ctx, id)
	cancel()
}

func (a *App) authView() *AuthView {
	user, deviceID, expiresAt := a.auth.Snapshot()
	a.mu.Lock()
	originValue := ""
	if a.origin != nil {
		originValue = a.origin.String()
	}
	a.mu.Unlock()
	return &AuthView{
		Authenticated: a.auth.AccessToken() != "", Origin: originValue,
		DeviceID: deviceID, ExpiresAt: expiresAt, User: user,
	}
}

func (a *App) context() context.Context {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.ctx != nil {
		return a.ctx
	}
	return context.Background()
}

func validateManifest(manifest api.PlatformManifest) error {
	if manifest.PlatformCode == "" || manifest.LoginURL == "" || len(manifest.AllowedOrigins) == 0 {
		return errors.New("平台登录清单不完整")
	}
	loginURL, err := url.Parse(manifest.LoginURL)
	if err != nil || !loginURL.IsAbs() || loginURL.User != nil || loginURL.Scheme != "https" {
		return errors.New("平台登录地址不安全")
	}
	loginOrigin := strings.ToLower(loginURL.Scheme + "://" + loginURL.Host)
	allowed := false
	for _, value := range manifest.AllowedOrigins {
		candidate, err := url.Parse(value)
		if err == nil && candidate.IsAbs() && strings.EqualFold(candidate.Scheme+"://"+candidate.Host, loginOrigin) {
			allowed = true
			break
		}
	}
	if !allowed {
		return errors.New("平台登录地址不在 allowed_origins")
	}
	if manifest.BundleSchemaVersion != 2 {
		return errors.New("平台不支持 Bundle v2")
	}
	return nil
}

func validateOpenManifest(manifest api.PlatformManifest) error {
	if err := validateManifest(manifest); err != nil {
		return err
	}
	homeURL, err := url.Parse(manifest.HomeURL)
	if err != nil || !homeURL.IsAbs() || homeURL.User != nil || homeURL.Scheme != "https" {
		return errors.New("平台首页地址不安全")
	}
	homeOrigin := strings.ToLower(homeURL.Scheme + "://" + homeURL.Host)
	for _, value := range manifest.AllowedOrigins {
		candidate, parseErr := url.Parse(value)
		if parseErr == nil && candidate.IsAbs() && strings.EqualFold(candidate.Scheme+"://"+candidate.Host, homeOrigin) {
			return nil
		}
	}
	return errors.New("平台首页地址不在 allowed_origins")
}

func validateAccountInput(input AccountInput) error {
	if input.Kind != "selfmedia" && input.Kind != "metric" {
		return errors.New("账号类型必须是 selfmedia 或 metric")
	}
	if input.AccountID <= 0 {
		return errors.New("账号 ID 无效")
	}
	return nil
}

func withPrimaryOrigin(bundle api.BundleV2, manifest api.PlatformManifest) api.BundleV2 {
	if strings.TrimSpace(bundle.PrimaryOrigin) != "" {
		return bundle
	}
	allowed := make(map[string]bool, len(manifest.AllowedOrigins))
	for _, value := range manifest.AllowedOrigins {
		parsed, err := url.Parse(value)
		if err == nil && parsed.IsAbs() {
			allowed[strings.ToLower(parsed.Scheme+"://"+parsed.Host)] = true
		}
	}
	domain := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(bundle.Domain)), ".")
	if parsed, err := url.Parse(domain); err == nil && parsed.Hostname() != "" {
		domain = strings.ToLower(parsed.Hostname())
	}
	for _, item := range bundle.Origins {
		parsed, err := url.Parse(item.Origin)
		origin := ""
		if err == nil && parsed.IsAbs() {
			origin = strings.ToLower(parsed.Scheme + "://" + parsed.Host)
		}
		if allowed[origin] && domain != "" && strings.EqualFold(parsed.Hostname(), domain) {
			bundle.PrimaryOrigin = origin
			return bundle
		}
	}
	for _, item := range bundle.Origins {
		parsed, err := url.Parse(item.Origin)
		if err != nil || !parsed.IsAbs() {
			continue
		}
		origin := strings.ToLower(parsed.Scheme + "://" + parsed.Host)
		if allowed[origin] {
			bundle.PrimaryOrigin = origin
			return bundle
		}
	}
	loginURL, err := url.Parse(manifest.LoginURL)
	if err == nil && loginURL.IsAbs() {
		origin := strings.ToLower(loginURL.Scheme + "://" + loginURL.Host)
		if allowed[origin] {
			bundle.PrimaryOrigin = origin
		}
	}
	return bundle
}

func terminalStatus(status string) bool {
	switch status {
	case "success", "failed", "action_required", "expired", "cancelled", "rejected", "conflict":
		return true
	default:
		return false
	}
}

func localSessionTerminal(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "cancelled", "closed", "failed", "expired":
		return true
	default:
		return false
	}
}

func randomID() (string, error) {
	buffer := make([]byte, 16)
	if _, err := rand.Read(buffer); err != nil {
		return "", err
	}
	buffer[6] = (buffer[6] & 0x0f) | 0x40
	buffer[8] = (buffer[8] & 0x3f) | 0x80
	hexValue := hex.EncodeToString(buffer)
	return hexValue[0:8] + "-" + hexValue[8:12] + "-" + hexValue[12:16] + "-" + hexValue[16:20] + "-" + hexValue[20:32], nil
}

func versionLess(current, minimum string) bool {
	if strings.TrimSpace(minimum) == "" {
		return false
	}
	parse := func(value string) [3]int {
		var out [3]int
		parts := strings.Split(strings.TrimPrefix(value, "v"), ".")
		for index := 0; index < len(parts) && index < 3; index++ {
			digits := parts[index]
			if cut := strings.IndexAny(digits, "-+"); cut >= 0 {
				digits = digits[:cut]
			}
			out[index], _ = strconv.Atoi(digits)
		}
		return out
	}
	a, b := parse(current), parse(minimum)
	for index := range a {
		if a[index] != b[index] {
			return a[index] < b[index]
		}
	}
	return false
}
