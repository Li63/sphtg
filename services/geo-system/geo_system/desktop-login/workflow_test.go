package main

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yuanxujie/geo-system/desktop-login/internal/api"
	"github.com/yuanxujie/geo-system/desktop-login/internal/auth"
	"github.com/yuanxujie/geo-system/desktop-login/internal/browser"
	"github.com/yuanxujie/geo-system/desktop-login/internal/sidecar"
)

type workflowSidecar struct {
	mu sync.Mutex

	browserPath      string
	opened           []sidecar.OpenParams
	openedAuthorized []sidecar.OpenAuthenticatedParams
	status           sidecar.Status
	collected        sidecar.CollectResult
	statusCalls      int
	collectCalls     int
	confirmCalls     int
	closeCalls       int
}

func (s *workflowSidecar) SetBrowserPath(path string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.browserPath = path
	return nil
}

func (s *workflowSidecar) Open(_ context.Context, params sidecar.OpenParams) (*sidecar.Status, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.opened = append(s.opened, params)
	status := s.status
	return &status, nil
}

func (s *workflowSidecar) OpenAuthenticated(_ context.Context, params sidecar.OpenAuthenticatedParams) (*sidecar.Status, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.openedAuthorized = append(s.openedAuthorized, params)
	status := s.status
	return &status, nil
}

func (s *workflowSidecar) Status(_ context.Context, _ string) (*sidecar.Status, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.statusCalls++
	status := s.status
	return &status, nil
}

func (s *workflowSidecar) Confirm(_ context.Context, _ string) (*sidecar.Status, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.confirmCalls++
	status := s.status
	return &status, nil
}

func (s *workflowSidecar) Collect(_ context.Context, _ string) (*sidecar.CollectResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.collectCalls++
	result := s.collected
	if result.Complete {
		result.LoggedIn = true
		if result.CheckedAt.IsZero() {
			result.CheckedAt = time.Now().UTC()
		}
	}
	return &result, nil
}

func (s *workflowSidecar) CloseSession(context.Context, string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closeCalls++
	return nil
}

func (s *workflowSidecar) Close() error { return nil }

func workflowManifest() api.PlatformManifest {
	return api.PlatformManifest{
		Kind: "selfmedia", PlatformCode: "demo", Name: "Demo",
		LoginURL: "https://app.example.com/login", HomeURL: "https://app.example.com/home",
		AllowedOrigins:      []string{"https://app.example.com"},
		AuthCookieNames:     []string{"session"},
		AuthCookieGroups:    [][]string{{"session", "identity"}},
		RequiredCookieNames: []string{"session"},
		LoginRule:           json.RawMessage(`{"platform_code":"demo","home_url":"https://app.example.com/home"}`),
		RuleVersion:         "workflow-v1", BundleSchemaVersion: 2,
	}
}

func workflowAPIBundle() api.BundleV2 {
	return api.BundleV2{
		SchemaVersion: 2, Domain: "app.example.com", PrimaryOrigin: "https://app.example.com",
		Cookies: []api.CookieV2{{Name: "session", Value: "test-only", Domain: ".example.com", Path: "/", Secure: true}},
		Origins: []api.OriginStorage{{
			Origin: "https://app.example.com", LocalStorage: map[string]string{"identity": "test-only"},
		}},
	}
}

func workflowSidecarBundle() sidecar.BundleV2 {
	bundle := workflowAPIBundle()
	return sidecar.BundleV2{
		SchemaVersion: bundle.SchemaVersion, Domain: bundle.Domain, PrimaryOrigin: bundle.PrimaryOrigin,
		Cookies: []sidecar.CookieV2{{Name: "session", Value: "test-only", Domain: ".example.com", Path: "/", Secure: true}},
		Origins: []sidecar.OriginStorage{{
			Origin: "https://app.example.com", LocalStorage: map[string]string{"identity": "test-only"},
		}},
	}
}

func newWorkflowApp(t *testing.T, handler http.Handler, local *workflowSidecar) (*App, *trackingCloser) {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	base, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	client := api.New(base)
	client.SetAccessToken("workflow-access")
	client.SetDeviceIdentity("workflow-device", ed25519.NewKeyFromSeed(make([]byte, ed25519.SeedSize)))
	closer := &trackingCloser{}
	app := &App{
		ctx: context.Background(), api: client, origin: base, sidecar: local,
		runs: make(map[api.ID]*loginRun),
		detectBrowser: func() browser.Status {
			return browser.Status{Available: true, BrowserName: browser.ChromeName, ExecutablePath: "/test/chrome"}
		},
		startEgress: func(*api.Client, api.LoginSession) (io.Closer, string, error) {
			return closer, "http://127.0.0.1:19443", nil
		},
	}
	app.auth.Set("workflow-access", time.Now().Add(time.Hour), auth.User{ID: 1}, "workflow-device")
	return app, closer
}

func writeWorkflowJSON(t *testing.T, writer http.ResponseWriter, value any) {
	t.Helper()
	writer.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(writer).Encode(value); err != nil {
		t.Error(err)
	}
}

func TestDesktopLoginCreateAndReloginWorkflowsOffline(t *testing.T) {
	for _, test := range []struct {
		mode      string
		accountID int64
	}{
		{mode: "create"},
		{mode: "relogin", accountID: 91},
	} {
		t.Run(test.mode, func(t *testing.T) {
			manifest := workflowManifest()
			sessionID := api.ID("workflow-" + test.mode)
			resultAccountID := test.accountID
			if resultAccountID == 0 {
				resultAccountID = 101
			}
			var mu sync.Mutex
			createCalls, uploadCalls, statusCalls := 0, 0, 0
			var createRequest api.CreateSessionRequest
			handler := http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				switch {
				case request.Method == http.MethodPost && request.URL.Path == "/api/v1/desktop/login-sessions":
					mu.Lock()
					createCalls++
					_ = json.NewDecoder(request.Body).Decode(&createRequest)
					mu.Unlock()
					writeWorkflowJSON(t, writer, api.LoginSession{
						ID: sessionID, Status: "waiting_credentials", ExpiresAt: time.Now().Add(time.Hour),
						Manifest:     manifest,
						NetworkRoute: api.NetworkRoute{Mode: "proxy", Status: "ready", RequiresTunnel: true},
					})
				case request.Method == http.MethodGet && request.URL.Path == "/api/v1/desktop/login-sessions/"+string(sessionID):
					mu.Lock()
					statusCalls++
					currentStatusCall := statusCalls
					mu.Unlock()
					status := "waiting_credentials"
					if currentStatusCall > 1 {
						status = "success"
					}
					writeWorkflowJSON(t, writer, api.SessionStatus{ID: sessionID, Status: status, ResultAccountID: resultAccountID})
				case request.Method == http.MethodPost && request.URL.Path == "/api/v1/desktop/login-sessions/"+string(sessionID)+"/credentials":
					var upload api.UploadCredentialsRequest
					if err := json.NewDecoder(request.Body).Decode(&upload); err != nil {
						t.Error(err)
					}
					if upload.Bundle.PrimaryOrigin != "https://app.example.com" || upload.PlatformSubject != "subject-1" {
						t.Errorf("unexpected upload: %+v", upload)
					}
					mu.Lock()
					uploadCalls++
					mu.Unlock()
					writeWorkflowJSON(t, writer, api.SessionStatus{
						ID: sessionID, Status: "validating", ResultAccountID: resultAccountID,
					})
				default:
					t.Errorf("unexpected workflow request: %s %s", request.Method, request.URL.Path)
					http.NotFound(writer, request)
				}
			})
			local := &workflowSidecar{
				status: sidecar.Status{SessionID: string(sessionID), Status: "ready", LoggedIn: true, PageReady: true},
				collected: sidecar.CollectResult{
					Complete: true, Bundle: workflowSidecarBundle(), PlatformSubject: "subject-1",
				},
			}
			app, closer := newWorkflowApp(t, handler, local)

			session, err := app.BeginLogin(SessionInput{
				Kind: "selfmedia", PlatformCode: "demo", Mode: test.mode, TargetAccountID: test.accountID,
			})
			if err != nil {
				t.Fatal(err)
			}
			if session.ID != sessionID || len(local.opened) != 1 || local.opened[0].ProxyURL == "" || local.opened[0].Kind != manifest.Kind {
				t.Fatalf("login window not opened correctly: session=%+v params=%+v", session, local.opened)
			}
			progress, err := app.PollSession(string(sessionID))
			if err != nil {
				t.Fatal(err)
			}
			if !progress.Uploaded || progress.Server.Status != "validating" {
				t.Fatalf("credentials were not uploaded: %+v", progress)
			}
			if test.accountID > 0 && progress.Server.ResultAccountID != test.accountID {
				t.Fatalf("relogin created or returned a different account: target=%d result=%d", test.accountID, progress.Server.ResultAccountID)
			}
			// Cloud validation completes after the local context is closed. A later
			// timer poll must only read server state: it must not collect or upload
			// the credentials a second time.
			completed, err := app.PollSession(string(sessionID))
			if err != nil {
				t.Fatal(err)
			}
			if !completed.Uploaded || completed.Server.Status != "success" || completed.Server.ResultAccountID != resultAccountID {
				t.Fatalf("repeat poll lost completed account state: %+v", completed)
			}
			// User confirmation can race with polling in the UI. Once uploaded it is
			// an acknowledgement and must not call the already-closed sidecar.
			if err := app.ConfirmLogin(string(sessionID)); err != nil {
				t.Fatal(err)
			}
			if err := app.ConfirmLogin(string(sessionID)); err != nil {
				t.Fatal(err)
			}

			mu.Lock()
			gotCreateCalls, gotUploadCalls, gotStatusCalls, gotRequest := createCalls, uploadCalls, statusCalls, createRequest
			mu.Unlock()
			if gotCreateCalls != 1 || gotUploadCalls != 1 || gotStatusCalls != 2 {
				t.Fatalf("create calls=%d upload calls=%d status calls=%d", gotCreateCalls, gotUploadCalls, gotStatusCalls)
			}
			if gotRequest.Mode != test.mode || gotRequest.TargetAccountID != test.accountID {
				t.Fatalf("same-account workflow changed target: %+v", gotRequest)
			}
			if local.statusCalls != 1 || local.collectCalls != 1 || local.confirmCalls != 0 || local.closeCalls != 2 {
				t.Fatalf("unexpected sidecar calls: %+v", local)
			}
			if !closer.closed {
				t.Fatal("egress remained open after credential upload")
			}
		})
	}
}

func TestSohuLoginKeepsBrowserUntilCloudSuccess(t *testing.T) {
	for _, finalStatus := range []string{"failed", "success"} {
		t.Run(finalStatus, func(t *testing.T) {
			manifest := workflowManifest()
			manifest.PlatformCode = "sohu"
			const sessionID = api.ID("sohu-login-window")
			statusCalls, uploads := 0, 0
			handler := http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				switch {
				case request.Method == http.MethodPost && request.URL.Path == "/api/v1/desktop/login-sessions":
					writeWorkflowJSON(t, writer, api.LoginSession{ID: sessionID, Status: "waiting_credentials", Manifest: manifest})
				case request.Method == http.MethodGet && request.URL.Path == "/api/v1/desktop/login-sessions/"+string(sessionID):
					statusCalls++
					status := "waiting_credentials"
					if statusCalls > 1 {
						status = finalStatus
					}
					writeWorkflowJSON(t, writer, api.SessionStatus{ID: sessionID, Status: status})
				case request.Method == http.MethodPost && request.URL.Path == "/api/v1/desktop/login-sessions/"+string(sessionID)+"/credentials":
					uploads++
					writeWorkflowJSON(t, writer, api.SessionStatus{ID: sessionID, Status: "validating"})
				default:
					t.Errorf("unexpected request: %s %s", request.Method, request.URL.Path)
					http.NotFound(writer, request)
				}
			})
			local := &workflowSidecar{
				status:    sidecar.Status{SessionID: string(sessionID), Status: "ready", LoggedIn: true, PageReady: true},
				collected: sidecar.CollectResult{Complete: true, Bundle: workflowSidecarBundle()},
			}
			app, closer := newWorkflowApp(t, handler, local)
			if _, err := app.BeginLogin(SessionInput{Kind: "selfmedia", PlatformCode: "sohu", Mode: "relogin", TargetAccountID: 286}); err != nil {
				t.Fatal(err)
			}
			pending, err := app.PollSession(string(sessionID))
			if err != nil || !pending.Uploaded || pending.Server.Status != "validating" {
				t.Fatalf("upload did not reach validation: progress=%+v err=%v", pending, err)
			}
			if local.closeCalls != 0 || closer.closed {
				t.Fatal("Sohu browser closed before server-side commit")
			}
			completed, err := app.PollSession(string(sessionID))
			if err != nil || completed.Server.Status != finalStatus || uploads != 1 {
				t.Fatalf("unexpected validation result: progress=%+v uploads=%d err=%v", completed, uploads, err)
			}
			if finalStatus == "failed" {
				if local.closeCalls != 0 || closer.closed || !strings.Contains(completed.Local.Phase, "仍保留") {
					t.Fatalf("failed login did not retain diagnostic window: %+v", completed)
				}
			} else if local.closeCalls != 1 || !closer.closed {
				t.Fatalf("validated login did not close browser: closeCalls=%d closed=%v", local.closeCalls, closer.closed)
			}
		})
	}
}

func TestDesktopLoginIncompleteCollectionDoesNotUpload(t *testing.T) {
	manifest := workflowManifest()
	const sessionID = api.ID("workflow-incomplete")
	var uploadCalls int
	var mu sync.Mutex
	handler := http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		switch {
		case request.Method == http.MethodPost && request.URL.Path == "/api/v1/desktop/login-sessions":
			writeWorkflowJSON(t, writer, api.LoginSession{
				ID: sessionID, Status: "waiting_credentials", Manifest: manifest,
				NetworkRoute: api.NetworkRoute{Mode: "proxy", Status: "ready", RequiresTunnel: true},
			})
		case request.Method == http.MethodGet && request.URL.Path == "/api/v1/desktop/login-sessions/"+string(sessionID):
			writeWorkflowJSON(t, writer, api.SessionStatus{ID: sessionID, Status: "waiting_credentials"})
		case request.Method == http.MethodPost && strings.HasSuffix(request.URL.Path, "/credentials"):
			mu.Lock()
			uploadCalls++
			mu.Unlock()
			writeWorkflowJSON(t, writer, api.SessionStatus{ID: sessionID, Status: "validating"})
		default:
			http.NotFound(writer, request)
		}
	})
	local := &workflowSidecar{
		status:    sidecar.Status{SessionID: string(sessionID), Status: "ready", LoggedIn: true},
		collected: sidecar.CollectResult{Complete: false, Missing: []string{"session"}},
	}
	app, closer := newWorkflowApp(t, handler, local)
	if _, err := app.BeginLogin(SessionInput{Kind: "selfmedia", PlatformCode: "demo", Mode: "create"}); err != nil {
		t.Fatal(err)
	}
	progress, err := app.PollSession(string(sessionID))
	if err != nil {
		t.Fatal(err)
	}
	if progress.Uploaded || !strings.Contains(progress.Local.Note, "尚未检测到") {
		t.Fatalf("incomplete collection was not preserved: %+v", progress)
	}
	mu.Lock()
	gotUploads := uploadCalls
	mu.Unlock()
	if gotUploads != 0 || local.closeCalls != 0 || closer.closed {
		t.Fatalf("incomplete state uploaded or closed: uploads=%d local_close=%d egress_close=%v", gotUploads, local.closeCalls, closer.closed)
	}
}

func TestDesktopOpenSaveWorkflowIsIdempotentAndKeepsAccount(t *testing.T) {
	manifest := workflowManifest()
	const sessionID = api.ID("workflow-open")
	const accountID int64 = 42
	var mu sync.Mutex
	openCalls, uploadCalls, statusCalls := 0, 0, 0
	handler := http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		switch {
		case request.Method == http.MethodPost && request.URL.Path == "/api/v1/desktop/accounts/42/open-sessions":
			var body api.OpenAccountRequest
			if err := json.NewDecoder(request.Body).Decode(&body); err != nil {
				t.Error(err)
			}
			if body.Kind != "selfmedia" || body.ClientRequestID == "" {
				t.Errorf("unexpected open request: %+v", body)
			}
			mu.Lock()
			openCalls++
			mu.Unlock()
			writeWorkflowJSON(t, writer, api.OpenSessionResponse{
				ID: sessionID, Status: "waiting_credentials", Manifest: manifest,
				NetworkRoute: api.NetworkRoute{Mode: "proxy", Status: "ready", RequiresTunnel: true},
				Bundle:       workflowAPIBundle(),
			})
		case request.Method == http.MethodPost && request.URL.Path == "/api/v1/desktop/login-sessions/"+string(sessionID)+"/credentials":
			mu.Lock()
			uploadCalls++
			mu.Unlock()
			writeWorkflowJSON(t, writer, api.SessionStatus{ID: sessionID, Status: "validating", ResultAccountID: accountID})
		case request.Method == http.MethodGet && request.URL.Path == "/api/v1/desktop/login-sessions/"+string(sessionID):
			mu.Lock()
			statusCalls++
			mu.Unlock()
			writeWorkflowJSON(t, writer, api.SessionStatus{ID: sessionID, Status: "success", ResultAccountID: accountID})
		default:
			t.Errorf("unexpected open workflow request: %s %s", request.Method, request.URL.Path)
			http.NotFound(writer, request)
		}
	})
	local := &workflowSidecar{
		status: sidecar.Status{SessionID: string(sessionID), Status: "ready", LoggedIn: true},
		collected: sidecar.CollectResult{
			Complete: true, Bundle: workflowSidecarBundle(), PlatformSubject: "same-subject",
		},
	}
	app, closer := newWorkflowApp(t, handler, local)
	view, err := app.OpenPlatform(AccountInput{Kind: "selfmedia", AccountID: accountID})
	if err != nil {
		t.Fatal(err)
	}
	if view.AccountID != accountID || view.Mode != "open" || len(local.openedAuthorized) != 1 {
		t.Fatalf("unexpected open view or sidecar call: view=%+v calls=%d", view, len(local.openedAuthorized))
	}
	opened := local.openedAuthorized[0].OpenParams
	if opened.Kind != manifest.Kind || !reflect.DeepEqual(opened.AuthCookieGroups, manifest.AuthCookieGroups) || !reflect.DeepEqual(opened.Rule, manifest.LoginRule) {
		t.Fatalf("open workflow dropped login detection contract: kind=%s groups=%v rule=%s", opened.Kind, opened.AuthCookieGroups, opened.Rule)
	}
	first, err := app.SaveOpenSession(string(sessionID))
	if err != nil {
		t.Fatal(err)
	}
	second, err := app.SaveOpenSession(string(sessionID))
	if err != nil {
		t.Fatal(err)
	}
	if !first.Uploaded || !second.Uploaded || second.Server.Status != "success" || second.Server.ResultAccountID != accountID {
		t.Fatalf("open save did not retain account: first=%+v second=%+v", first, second)
	}
	mu.Lock()
	gotOpen, gotUpload, gotStatus := openCalls, uploadCalls, statusCalls
	mu.Unlock()
	if gotOpen != 1 || gotUpload != 1 || gotStatus != 1 {
		t.Fatalf("open=%d upload=%d status=%d", gotOpen, gotUpload, gotStatus)
	}
	if local.collectCalls != 1 || local.closeCalls != 1 || !closer.closed {
		t.Fatalf("duplicate save touched local session: collect=%d close=%d egress_close=%v", local.collectCalls, local.closeCalls, closer.closed)
	}
}

func TestFailedLocalOpenReportsNetworkCauseWithoutSaving(t *testing.T) {
	const sessionID = api.ID("failed-local-open")
	var uploaded bool
	handler := http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		switch {
		case request.Method == http.MethodPost && request.URL.Path == "/api/v1/desktop/accounts/42/open-sessions":
			writeWorkflowJSON(t, writer, api.OpenSessionResponse{
				ID: sessionID, Status: "waiting_credentials", ExpiresAt: time.Now().Add(time.Minute),
				Manifest:     workflowManifest(),
				NetworkRoute: api.NetworkRoute{Mode: "local", Status: "ready"},
				Bundle:       workflowAPIBundle(),
			})
		case request.Method == http.MethodGet && request.URL.Path == "/api/v1/desktop/login-sessions/"+string(sessionID):
			writeWorkflowJSON(t, writer, api.SessionStatus{ID: sessionID, Status: "waiting_credentials"})
		case request.Method == http.MethodDelete && request.URL.Path == "/api/v1/desktop/login-sessions/"+string(sessionID):
			writer.WriteHeader(http.StatusNoContent)
		case request.Method == http.MethodPost && strings.HasSuffix(request.URL.Path, "/credentials"):
			uploaded = true
		default:
			t.Errorf("unexpected request: %s %s", request.Method, request.URL.Path)
			http.NotFound(writer, request)
		}
	})
	local := &workflowSidecar{status: sidecar.Status{
		SessionID: string(sessionID), Status: "failed", Note: "本机网络无法打开平台首页，请检查本机网络或代理设置后重试",
	}}
	app, closer := newWorkflowApp(t, handler, local)
	if _, err := app.OpenPlatform(AccountInput{Kind: "selfmedia", AccountID: 42}); err != nil {
		t.Fatal(err)
	}
	progress, err := app.PollSession(string(sessionID))
	if err != nil {
		t.Fatal(err)
	}
	if uploaded || !closer.closed || progress.Server.Status != "failed" ||
		progress.Server.ErrorCode != "local_open_failed" ||
		!strings.Contains(progress.Server.ErrorMessage, "本机网络") {
		t.Fatalf("local open failure was misreported or uploaded: %+v uploaded=%v", progress, uploaded)
	}
}
