package main

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/yuanxujie/geo-system/desktop-login/internal/api"
	"github.com/yuanxujie/geo-system/desktop-login/internal/auth"
	"github.com/yuanxujie/geo-system/desktop-login/internal/browser"
	"github.com/yuanxujie/geo-system/desktop-login/internal/sidecar"
)

type trackingCloser struct{ closed bool }

func (c *trackingCloser) Close() error {
	c.closed = true
	return nil
}

func TestVersionLess(t *testing.T) {
	for _, test := range []struct {
		current, minimum string
		want             bool
	}{
		{"0.1.0", "0.1.0", false},
		{"0.1.0", "0.2.0", true},
		{"1.2.3", "1.2.2", false},
		{"1.2.3", "", false},
	} {
		if got := versionLess(test.current, test.minimum); got != test.want {
			t.Fatalf("versionLess(%q,%q)=%v want %v", test.current, test.minimum, got, test.want)
		}
	}
}

func TestBrowserStatusDoesNotExposeExecutablePath(t *testing.T) {
	app := &App{detectBrowser: func() browser.Status {
		return browser.Status{Available: true, BrowserName: browser.ChromeName, ExecutablePath: `C:\\secret\\chrome.exe`}
	}}
	status := app.BrowserStatus()
	if !status.Available || status.BrowserName != browser.ChromeName || status.DownloadURL != browser.ChromeDownloadURL {
		t.Fatalf("unexpected browser status: %+v", status)
	}
}

func TestOpenChromeDownloadUsesFixedOfficialURL(t *testing.T) {
	var opened string
	app := &App{openExternal: func(_ context.Context, url string) { opened = url }}
	app.OpenChromeDownload()
	if opened != browser.ChromeDownloadURL {
		t.Fatalf("opened %q, want %q", opened, browser.ChromeDownloadURL)
	}
}

func TestBeginLoginRejectsMissingChromeBeforeCloudSession(t *testing.T) {
	app := &App{detectBrowser: func() browser.Status {
		return browser.Status{BrowserName: browser.ChromeName}
	}}
	_, err := app.BeginLogin(SessionInput{Kind: "selfmedia", PlatformCode: "demo", Mode: "create"})
	if err == nil || err.Error() != "未检测到 Google Chrome，请先下载安装" {
		t.Fatalf("missing Chrome error=%v", err)
	}
}

func TestValidateManifest(t *testing.T) {
	valid := api.PlatformManifest{
		PlatformCode: "demo", LoginURL: "https://login.example.com/start",
		AllowedOrigins: []string{"https://login.example.com"}, BundleSchemaVersion: 2,
		Compatibility: "portable_verified",
	}
	if err := validateManifest(valid); err != nil {
		t.Fatal(err)
	}
	invalid := valid
	invalid.LoginURL = "https://evil.example.net/login"
	if err := validateManifest(invalid); err == nil {
		t.Fatal("foreign login URL accepted")
	}
}

func TestValidateOpenManifestRequiresAllowedHTTPSHome(t *testing.T) {
	valid := api.PlatformManifest{
		PlatformCode: "demo", LoginURL: "https://login.example.com/start",
		HomeURL:             "https://app.example.com/home",
		AllowedOrigins:      []string{"https://login.example.com", "https://app.example.com"},
		BundleSchemaVersion: 2,
	}
	if err := validateOpenManifest(valid); err != nil {
		t.Fatal(err)
	}
	invalid := valid
	invalid.HomeURL = "https://evil.example.net/home"
	if err := validateOpenManifest(invalid); err == nil {
		t.Fatal("foreign home URL accepted")
	}
}

func TestOpenPlatformViewCannotExposeCredentialBundle(t *testing.T) {
	encoded, err := json.Marshal(OpenPlatformView{
		ID: "session-1", Mode: "open", AccountID: 9,
		Manifest: api.PlatformManifest{PlatformCode: "demo", HomeURL: "https://app.example.com"},
	})
	if err != nil {
		t.Fatal(err)
	}
	value := string(encoded)
	for _, forbidden := range []string{"\"bundle\"", "\"cookies\"", "\"local_storage\"", "\"session_storage\""} {
		if strings.Contains(value, forbidden) {
			t.Fatalf("safe Wails view leaked %q: %s", forbidden, value)
		}
	}
}

func TestValidateAccountInput(t *testing.T) {
	if err := validateAccountInput(AccountInput{Kind: "metric", AccountID: 1}); err != nil {
		t.Fatal(err)
	}
	if err := validateAccountInput(AccountInput{Kind: "unknown", AccountID: 1}); err == nil {
		t.Fatal("invalid kind accepted")
	}
	if err := validateAccountInput(AccountInput{Kind: "metric", AccountID: 0}); err == nil {
		t.Fatal("invalid id accepted")
	}
}

func TestWithPrimaryOriginAdaptsDesktopSidecar(t *testing.T) {
	manifest := api.PlatformManifest{
		LoginURL:       "https://login.example.com/start",
		AllowedOrigins: []string{"https://login.example.com", "https://app.example.com"},
	}
	bundle := api.BundleV2{Domain: "app.example.com", Origins: []api.OriginStorage{{Origin: "https://app.example.com"}}}
	bundle = withPrimaryOrigin(bundle, manifest)
	if bundle.PrimaryOrigin != "https://app.example.com" {
		t.Fatalf("primary origin=%q", bundle.PrimaryOrigin)
	}
}

func TestConfirmLoginIsIdempotentAfterCredentialUpload(t *testing.T) {
	const sessionID = api.ID("uploaded-session")
	app := &App{runs: map[api.ID]*loginRun{
		sessionID: {Session: api.LoginSession{ID: sessionID}, Uploaded: true},
	}}

	// A nil sidecar intentionally proves the completed path returns before an
	// RPC call can hit the already-closed local browser session.
	if err := app.ConfirmLogin(string(sessionID)); err != nil {
		t.Fatalf("repeat confirm after upload: %v", err)
	}
	if err := app.ConfirmLogin("already-finished-session"); err != nil {
		t.Fatalf("confirm after terminal cleanup: %v", err)
	}
}

func TestConfirmLoginPreservesUncertainUploadWhenStatusUnavailable(t *testing.T) {
	var cancelRequests int
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Method == http.MethodDelete {
			cancelRequests++
			writer.WriteHeader(http.StatusNoContent)
			return
		}
		writer.Header().Set("Content-Type", "application/json")
		writer.WriteHeader(http.StatusServiceUnavailable)
		_, _ = writer.Write([]byte(`{"code":"temporarily_unavailable","message":"retry"}`))
	}))
	defer server.Close()

	const sessionID = api.ID("confirm-upload-uncertain")
	app := authenticatedTestApp(t, server.URL, &loginRun{
		Session: api.LoginSession{ID: sessionID}, UploadAttempted: true, UploadUncertain: true,
	})
	err := app.ConfirmLogin(string(sessionID))
	if err == nil || !strings.Contains(err.Error(), "服务端候选已保留") {
		t.Fatalf("uncertain upload error=%v", err)
	}
	if cancelRequests != 0 {
		t.Fatalf("uncertain upload was destructively cancelled: %d", cancelRequests)
	}
	app.mu.Lock()
	run := app.runs[sessionID]
	app.mu.Unlock()
	if run == nil || !run.LocalLost || !run.UploadAttempted || !run.UploadUncertain {
		t.Fatalf("uncertain candidate was not preserved: %+v", run)
	}
}

func TestConfirmLoginPreservesUncertainUploadWhenStatusUnknown(t *testing.T) {
	var cancelRequests int
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Method == http.MethodDelete {
			cancelRequests++
			writer.WriteHeader(http.StatusNoContent)
			return
		}
		writer.Header().Set("Content-Type", "application/json")
		_, _ = writer.Write([]byte(`{"id":"confirm-upload-unknown","status":"future_state","expires_at":"2030-01-01T00:00:00Z"}`))
	}))
	defer server.Close()

	const sessionID = api.ID("confirm-upload-unknown")
	app := authenticatedTestApp(t, server.URL, &loginRun{
		Session: api.LoginSession{ID: sessionID}, UploadAttempted: true, UploadUncertain: true,
	})
	err := app.ConfirmLogin(string(sessionID))
	if err == nil || !strings.Contains(err.Error(), "服务端候选已保留") {
		t.Fatalf("unknown upload status error=%v", err)
	}
	if cancelRequests != 0 {
		t.Fatalf("unknown upload status was destructively cancelled: %d", cancelRequests)
	}
	app.mu.Lock()
	run := app.runs[sessionID]
	app.mu.Unlock()
	if run == nil || !run.LocalLost || !run.UploadAttempted || !run.UploadUncertain {
		t.Fatalf("unknown candidate was not preserved: %+v", run)
	}
}

func TestConfirmLoginReconcilesAcceptedUploadBeforeCancellation(t *testing.T) {
	var cancelRequests int
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Method == http.MethodDelete {
			cancelRequests++
			writer.WriteHeader(http.StatusNoContent)
			return
		}
		writer.Header().Set("Content-Type", "application/json")
		_, _ = writer.Write([]byte(`{"id":"confirm-upload-accepted","status":"validating","expires_at":"2030-01-01T00:00:00Z"}`))
	}))
	defer server.Close()

	const sessionID = api.ID("confirm-upload-accepted")
	app := authenticatedTestApp(t, server.URL, &loginRun{
		Session: api.LoginSession{ID: sessionID}, UploadAttempted: true, UploadUncertain: true,
	})
	if err := app.ConfirmLogin(string(sessionID)); err != nil {
		t.Fatalf("reconcile accepted upload: %v", err)
	}
	if cancelRequests != 0 {
		t.Fatalf("accepted upload was destructively cancelled: %d", cancelRequests)
	}
	app.mu.Lock()
	run := app.runs[sessionID]
	app.mu.Unlock()
	if run == nil || !run.LocalLost || !run.Uploaded || run.UploadUncertain {
		t.Fatalf("accepted candidate was not reconciled: %+v", run)
	}
}

func TestConfirmLoginPreservesAttemptedUploadWhenCloudStillReportsWaiting(t *testing.T) {
	var cancelRequests int
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Method == http.MethodDelete {
			cancelRequests++
			writer.WriteHeader(http.StatusNoContent)
			return
		}
		writer.Header().Set("Content-Type", "application/json")
		_, _ = writer.Write([]byte(`{"id":"confirm-upload-absent","status":"waiting_credentials","expires_at":"2030-01-01T00:00:00Z"}`))
	}))
	defer server.Close()

	const sessionID = api.ID("confirm-upload-absent")
	app := authenticatedTestApp(t, server.URL, &loginRun{
		Session: api.LoginSession{ID: sessionID}, UploadAttempted: true, UploadUncertain: true,
	})
	err := app.ConfirmLogin(string(sessionID))
	if err == nil || !strings.Contains(err.Error(), "服务端候选已保留") {
		t.Fatalf("waiting upload status error=%v", err)
	}
	if cancelRequests != 0 {
		t.Fatalf("in-flight upload was destructively cancelled: %d", cancelRequests)
	}
	app.mu.Lock()
	run := app.runs[sessionID]
	app.mu.Unlock()
	if run == nil || !run.LocalLost || !run.UploadAttempted || !run.UploadUncertain {
		t.Fatalf("in-flight candidate was not preserved: %+v", run)
	}
}

func TestConfirmLoginCancelsSessionOnlyWhenNeverUploaded(t *testing.T) {
	var statusRequests, cancelRequests int
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Method == http.MethodDelete {
			cancelRequests++
			writer.WriteHeader(http.StatusNoContent)
			return
		}
		statusRequests++
		writer.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()

	const sessionID = api.ID("confirm-never-uploaded")
	app := authenticatedTestApp(t, server.URL, &loginRun{Session: api.LoginSession{ID: sessionID}})
	if err := app.ConfirmLogin(string(sessionID)); err != nil {
		t.Fatalf("cancel never-uploaded session: %v", err)
	}
	if statusRequests != 0 || cancelRequests != 1 {
		t.Fatalf("never-uploaded requests: status=%d cancel=%d", statusRequests, cancelRequests)
	}
}

func TestUploadedSessionProgressDoesNotNeedLocalBrowser(t *testing.T) {
	const sessionID = api.ID("uploaded-session")
	server := api.SessionStatus{ID: sessionID, Status: "validating"}
	progress, ok := uploadedSessionProgress(server, loginRun{
		Session:  api.LoginSession{ID: sessionID},
		Uploaded: true,
	})
	if !ok || progress == nil {
		t.Fatal("uploaded session was not handled without the local browser")
	}
	if !progress.Uploaded || !progress.Local.LoggedIn || progress.Local.SessionID != string(sessionID) {
		t.Fatalf("unexpected uploaded progress: %+v", progress)
	}
	if progress.Server.Status != "validating" {
		t.Fatalf("server status=%q", progress.Server.Status)
	}

	if progress, ok := uploadedSessionProgress(server, loginRun{Session: api.LoginSession{ID: sessionID}}); ok || progress != nil {
		t.Fatal("non-uploaded session incorrectly skipped local browser status")
	}
}

func TestWaitingStatusDoesNotClearUploadUncertainty(t *testing.T) {
	const sessionID = api.ID("upload-still-in-flight")
	run := &loginRun{
		Session: api.LoginSession{ID: sessionID}, UploadAttempted: true, UploadUncertain: true,
	}
	app := &App{runs: map[api.ID]*loginRun{sessionID: run}}
	if progress, reconciled := app.applyReconciledUploadStatus(*run, api.SessionStatus{
		ID: sessionID, Status: "waiting_credentials",
	}); reconciled || progress != nil {
		t.Fatalf("stale waiting status was treated as definitive: reconciled=%v progress=%+v", reconciled, progress)
	}
	if !run.UploadAttempted || !run.UploadUncertain {
		t.Fatalf("stale waiting status cleared upload uncertainty: %+v", run)
	}
}

func TestCloseLocalSessionClosesEgressProxy(t *testing.T) {
	const sessionID = api.ID("egress-session")
	closer := &trackingCloser{}
	app := &App{runs: map[api.ID]*loginRun{
		sessionID: {Session: api.LoginSession{ID: sessionID}, Egress: closer},
	}}
	app.closeLocalSession(sessionID)
	if !closer.closed {
		t.Fatal("local egress proxy was not closed")
	}
	if app.hasActiveSession() {
		t.Fatal("local session remained registered")
	}
}

func TestShutdownCleanupDoesNotCancelUploadedPendingSession(t *testing.T) {
	const sessionID = api.ID("pending-session")
	closer := &trackingCloser{}
	app := &App{runs: map[api.ID]*loginRun{
		sessionID: {Session: api.LoginSession{ID: sessionID}, Uploaded: true, Egress: closer},
	}}
	// Uploaded cleanup must not touch a sidecar or cloud client. Nil dependencies
	// intentionally prove the shutdown path only releases local resources.
	app.cancelAllSessions()
	if !closer.closed || app.hasActiveSession() {
		t.Fatalf("uploaded local cleanup incomplete: closed=%v active=%v", closer.closed, app.hasActiveSession())
	}
}

func TestShutdownCleanupDoesNotCancelUploadUncertainSession(t *testing.T) {
	var cancelRequests int
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Method == http.MethodDelete {
			cancelRequests++
		}
		writer.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()

	const sessionID = api.ID("uncertain-session")
	closer := &trackingCloser{}
	app := &App{api: signedTestAPIClient(t, server.URL), runs: map[api.ID]*loginRun{
		sessionID: {Session: api.LoginSession{ID: sessionID}, UploadUncertain: true, Egress: closer},
	}}
	app.cancelAllSessions()
	if cancelRequests != 0 || !closer.closed || app.hasActiveSession() {
		t.Fatalf("uncertain cleanup: cancels=%d closed=%v active=%v", cancelRequests, closer.closed, app.hasActiveSession())
	}
}

func TestUploadResponseLossReconcilesAcceptedUploadBeforeExit(t *testing.T) {
	var cancelRequests int
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		if request.Method == http.MethodDelete {
			cancelRequests++
			writer.WriteHeader(http.StatusNoContent)
			return
		}
		_, _ = writer.Write([]byte(`{"id":"upload-lost","status":"validating","expires_at":"2030-01-01T00:00:00Z"}`))
	}))
	defer server.Close()
	client := signedTestAPIClient(t, server.URL)
	closer := &trackingCloser{}
	run := &loginRun{
		Session:         api.LoginSession{ID: "upload-lost"},
		UploadAttempted: true, UploadUncertain: true, Egress: closer,
	}
	app := &App{api: client, runs: map[api.ID]*loginRun{"upload-lost": run}}
	progress, ok := app.reconcileUploadStatus(client, *run)
	if !ok || progress == nil || !progress.Uploaded || progress.Server.Status != "validating" || !run.Uploaded || run.UploadUncertain {
		t.Fatalf("accepted upload was not reconciled: ok=%v progress=%+v run=%+v", ok, progress, run)
	}
	app.cancelAllSessions()
	if cancelRequests != 0 || !closer.closed || app.hasActiveSession() {
		t.Fatalf("shutdown cancelled accepted upload: cancels=%d closed=%v active=%v", cancelRequests, closer.closed, app.hasActiveSession())
	}
}

func TestUploadStatusUnavailableIsPreservedOnExit(t *testing.T) {
	var cancelRequests int
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		if request.Method == http.MethodDelete {
			cancelRequests++
			writer.WriteHeader(http.StatusNoContent)
			return
		}
		writer.WriteHeader(http.StatusServiceUnavailable)
		_, _ = writer.Write([]byte(`{"code":"temporarily_unavailable","message":"retry"}`))
	}))
	defer server.Close()
	client := signedTestAPIClient(t, server.URL)
	closer := &trackingCloser{}
	run := &loginRun{
		Session:         api.LoginSession{ID: "upload-uncertain"},
		UploadAttempted: true, UploadUncertain: true, Egress: closer,
	}
	app := &App{api: client, runs: map[api.ID]*loginRun{"upload-uncertain": run}}
	if progress, ok := app.reconcileUploadStatus(client, *run); ok || progress != nil {
		t.Fatalf("unavailable status was treated as definitive: ok=%v progress=%+v", ok, progress)
	}
	if !run.UploadUncertain {
		t.Fatal("unavailable status cleared the upload uncertainty")
	}
	app.cancelAllSessions()
	if cancelRequests != 0 || !closer.closed || app.hasActiveSession() {
		t.Fatalf("shutdown cancelled uncertain upload: cancels=%d closed=%v active=%v", cancelRequests, closer.closed, app.hasActiveSession())
	}
}

func signedTestAPIClient(t *testing.T, rawURL string) *api.Client {
	t.Helper()
	base, err := url.Parse(rawURL)
	if err != nil {
		t.Fatal(err)
	}
	client := api.New(base)
	client.SetAccessToken("access")
	client.SetDeviceIdentity("device", ed25519.NewKeyFromSeed(make([]byte, ed25519.SeedSize)))
	return client
}

func authenticatedTestApp(t *testing.T, rawURL string, run *loginRun) *App {
	t.Helper()
	origin, err := url.Parse(rawURL)
	if err != nil {
		t.Fatal(err)
	}
	client := signedTestAPIClient(t, rawURL)
	app := &App{
		api: client, origin: origin, sidecar: sidecar.New("unused", nil),
		runs: map[api.ID]*loginRun{run.Session.ID: run},
	}
	app.auth.Set("access", time.Now().Add(time.Hour), auth.User{ID: 1}, "device")
	return app
}

func TestValidateSessionNetworkRouteAllowsReadyRoutesWithoutTunnelBinding(t *testing.T) {
	for _, route := range []api.NetworkRoute{
		{},
		{Mode: "unknown", Status: "ready", RequiresTunnel: true},
		{Mode: "proxy", Status: "proxy_unavailable", RequiresTunnel: true},
	} {
		if err := validateSessionNetworkRoute(route); err == nil {
			t.Fatalf("invalid route accepted: %+v", route)
		}
	}
	for _, route := range []api.NetworkRoute{
		{Mode: "local", Status: "ready"},
		{Mode: "proxy", Status: "ready", RequiresTunnel: true},
		{Mode: "direct", Status: "ready", RequiresTunnel: true},
		{Mode: "proxy", Status: "ready", AllowLocalFallback: true},
		{Mode: "direct", Status: "ready"},
	} {
		if err := validateSessionNetworkRoute(route); err != nil {
			t.Fatalf("ready route rejected: %+v: %v", route, err)
		}
	}
}

func TestConfirmationRequiredIsPendingNotTerminal(t *testing.T) {
	if terminalStatus("confirmation_required") {
		t.Fatal("confirmation_required must remain actionable")
	}
	if !terminalStatus("success") || !terminalStatus("conflict") {
		t.Fatal("terminal server states were not recognized")
	}
}

func TestStartupFallbackStillReturnsAuthenticatedLoopbackProxy(t *testing.T) {
	app := &App{}
	session := api.LoginSession{
		ID:           "direct-only",
		ExpiresAt:    time.Now().Add(time.Minute),
		NetworkRoute: api.NetworkRoute{Mode: "direct", Status: "ready", AllowLocalFallback: true},
		Manifest: api.PlatformManifest{
			AllowedOrigins: []string{"https://platform.test"},
		},
	}
	proxy, proxyURL, err := app.startSessionEgress(nil, session)
	if err != nil {
		t.Fatal(err)
	}
	defer proxy.Close()
	parsed, err := url.Parse(proxyURL)
	if err != nil || parsed.Scheme != "http" || parsed.Hostname() != "127.0.0.1" || parsed.User == nil {
		t.Fatalf("unsafe fallback proxy URL %q: %v", proxyURL, err)
	}
	if password, ok := parsed.User.Password(); parsed.User.Username() == "" || !ok || password == "" {
		t.Fatalf("fallback proxy is not authenticated: %q", proxyURL)
	}
}

func TestLegacyProxyRouteStillUsesLocalNetworkWithoutEgressToken(t *testing.T) {
	app := &App{}
	session := api.LoginSession{
		ID: "proxy-required", ExpiresAt: time.Now().Add(time.Minute),
		NetworkRoute: api.NetworkRoute{Mode: "proxy", Status: "ready", AllowLocalFallback: false},
		Manifest:     api.PlatformManifest{AllowedOrigins: []string{"https://platform.test"}},
	}
	proxy, proxyURL, err := app.startSessionEgress(nil, session)
	if err != nil || proxy == nil || proxyURL == "" {
		t.Fatalf("legacy route did not start local proxy: proxy=%v url=%q err=%v", proxy, proxyURL, err)
	}
	defer proxy.Close()
}

func TestConfirmCandidateReconcilesTerminalStatusAfterResponseError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		if request.Method == http.MethodPost {
			writer.WriteHeader(http.StatusConflict)
			_, _ = writer.Write([]byte(`{"code":"invalid_state","message":"already terminal"}`))
			return
		}
		_, _ = writer.Write([]byte(`{"id":"pending-1","status":"success","result_account_id":42,"expires_at":"2030-01-01T00:00:00Z"}`))
	}))
	defer server.Close()
	base, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	client := api.New(base)
	client.SetAccessToken("access")
	client.SetDeviceIdentity("device", ed25519.NewKeyFromSeed(make([]byte, ed25519.SeedSize)))
	app := &App{api: client, origin: base, runs: map[api.ID]*loginRun{
		"pending-1": {Session: api.LoginSession{ID: "pending-1"}, Uploaded: true},
	}}
	app.auth.Set("access", time.Now().Add(time.Minute), auth.User{ID: 1}, "device")
	progress, err := app.ConfirmCandidate("pending-1")
	if err != nil {
		t.Fatal(err)
	}
	if progress == nil || progress.Server.Status != "success" || app.hasActiveSession() {
		t.Fatalf("terminal confirmation was not reconciled: progress=%+v active=%v", progress, app.hasActiveSession())
	}
}

func TestPendingSessionConvertsToUploadedRun(t *testing.T) {
	pending := api.PendingSession{
		ID: "pending-1", Status: "confirmation_required", Mode: "open",
		TargetAccountID: 42, AccountName: "shared", IsPublicPool: true,
		Manifest: api.PlatformManifest{Kind: "metric", PlatformCode: "doubao"},
	}
	run := loginRun{
		Session: pending.Session(), Mode: pending.Mode,
		AccountID: pending.TargetAccountID, Uploaded: true,
	}
	progress, ok := uploadedSessionProgress(
		api.SessionStatus{ID: pending.ID, Status: pending.Status}, run,
	)
	if !ok || progress == nil || !progress.Uploaded || progress.Server.Status != "confirmation_required" {
		t.Fatalf("unexpected pending progress: %+v", progress)
	}
}

func TestLocalSessionLostProgressIsTerminalAndActionable(t *testing.T) {
	const sessionID = api.ID("lost-session")
	progress := localSessionLostProgress(
		api.SessionStatus{ID: sessionID, Status: "waiting_credentials"},
		loginRun{Session: api.LoginSession{ID: sessionID}},
	)
	if progress.Server.Status != "cancelled" || progress.Server.ErrorCode != "local_session_lost" {
		t.Fatalf("unexpected server state: %+v", progress.Server)
	}
	if progress.Local.Status != "failed" || progress.Local.Note != localSessionLostMessage {
		t.Fatalf("unexpected local state: %+v", progress.Local)
	}
	if progress.Server.ErrorMessage != localSessionLostMessage {
		t.Fatalf("unexpected user message: %q", progress.Server.ErrorMessage)
	}
}

func TestLocalSessionTerminalRecognisesUserClosedWindow(t *testing.T) {
	for _, status := range []string{"cancelled", "closed", "failed", "expired"} {
		if !localSessionTerminal(status) {
			t.Fatalf("%q should end the local session", status)
		}
	}
	if localSessionTerminal("ready") {
		t.Fatal("ready session treated as terminal")
	}
}
