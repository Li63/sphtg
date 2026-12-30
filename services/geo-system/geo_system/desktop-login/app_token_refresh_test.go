package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yuanxujie/geo-system/desktop-login/internal/api"
	"github.com/yuanxujie/geo-system/desktop-login/internal/auth"
	"github.com/yuanxujie/geo-system/desktop-login/internal/identity"
	"github.com/yuanxujie/geo-system/desktop-login/internal/securestore"
	"github.com/yuanxujie/geo-system/desktop-login/internal/sidecar"
)

func tokenRefreshTestApp(t *testing.T, rawURL string, local *workflowSidecar, expiresAt time.Time) *App {
	t.Helper()
	base, err := url.Parse(rawURL)
	if err != nil {
		t.Fatal(err)
	}
	store := securestore.NewEphemeralForTesting()
	deviceIdentity, err := identity.LoadOrCreate(store)
	if err != nil {
		t.Fatal(err)
	}
	if err := auth.SaveRefresh(store, auth.PersistedRefresh{
		Origin: rawURL, DeviceID: "test-device", RefreshToken: "old-refresh",
		RefreshExpiresAt: time.Now().Add(time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	client := api.New(base)
	client.SetAccessToken("old-access")
	client.SetDeviceIdentity("test-device", deviceIdentity.Signer())
	const sessionID = api.ID("original-login-session")
	app := &App{
		ctx: context.Background(), store: store, identity: deviceIdentity,
		api: client, origin: base, sidecar: local,
		runs: map[api.ID]*loginRun{sessionID: {
			Session: api.LoginSession{ID: sessionID, Status: "waiting_credentials", ExpiresAt: time.Now().Add(time.Hour)},
			Mode:    "create",
		}},
	}
	app.auth.Set("old-access", expiresAt, auth.User{ID: 7}, "test-device")
	return app
}

func installRestoreTestOrigin(t *testing.T, server *httptest.Server) {
	t.Helper()
	previousOrigin := compiledEnterpriseOrigin
	previousTransport := http.DefaultTransport
	compiledEnterpriseOrigin = server.URL
	http.DefaultTransport = server.Client().Transport
	t.Cleanup(func() {
		compiledEnterpriseOrigin = previousOrigin
		http.DefaultTransport = previousTransport
	})
}

func TestLoginPollContinuesAfterConcurrentRestoreRotatesDeviceToken(t *testing.T) {
	oldStatusStarted := make(chan struct{})
	releaseOldStatus := make(chan struct{})
	refreshStarted := make(chan struct{})
	releaseRefresh := make(chan struct{})
	var oldReads, newReads, refreshes atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/api/v1/public/desktop/auth/refresh":
			refreshes.Add(1)
			close(refreshStarted)
			<-releaseRefresh
			writeWorkflowJSON(t, writer, api.RefreshResponse{
				AccessToken: "new-access", RefreshToken: "new-refresh", DeviceID: "test-device",
				AccessExpiresAt: time.Now().Add(time.Hour), RefreshExpiresAt: time.Now().Add(2 * time.Hour),
				User: auth.User{ID: 7},
			})
		case "/api/v1/desktop/login-sessions/original-login-session":
			switch request.Header.Get("Authorization") {
			case "Bearer old-access":
				oldReads.Add(1)
				close(oldStatusStarted)
				<-releaseOldStatus
				writer.WriteHeader(http.StatusUnauthorized)
				_, _ = writer.Write([]byte(`{"code":"invalid_device_token","error":"expired"}`))
			case "Bearer new-access":
				newReads.Add(1)
				writeWorkflowJSON(t, writer, api.SessionStatus{
					ID: "original-login-session", Status: "waiting_credentials",
					ExpiresAt: time.Now().Add(time.Hour),
				})
			default:
				writer.WriteHeader(http.StatusUnauthorized)
			}
		default:
			writer.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	installRestoreTestOrigin(t, server)
	local := &workflowSidecar{status: sidecar.Status{Status: "probing", PageReady: true}}
	app := tokenRefreshTestApp(t, server.URL, local, time.Now().Add(time.Hour))
	oldClient := app.api

	type pollResult struct {
		progress *SessionProgress
		err      error
	}
	polled := make(chan pollResult, 1)
	go func() {
		progress, err := app.PollSession("original-login-session")
		polled <- pollResult{progress, err}
	}()
	<-oldStatusStarted

	restored := make(chan error, 1)
	go func() {
		_, err := app.Restore()
		restored <- err
	}()
	<-refreshStarted
	// This request starts while Restore holds refreshMu. It must receive the
	// newly installed client, not the pointer read before the rotation.
	obtained := make(chan *api.Client, 1)
	go func() {
		client, _ := app.client()
		obtained <- client
	}()
	close(releaseRefresh)
	if err := <-restored; err != nil {
		t.Fatal(err)
	}
	if got := <-obtained; got != app.api || got == oldClient {
		t.Fatal("concurrent client lookup returned the revoked client")
	}
	close(releaseOldStatus)
	result := <-polled
	if result.err != nil || result.progress == nil || result.progress.Server.Status != "waiting_credentials" {
		t.Fatalf("original login poll did not resume: progress=%+v err=%v", result.progress, result.err)
	}
	if oldReads.Load() != 1 || newReads.Load() != 1 || refreshes.Load() != 1 {
		t.Fatalf("unexpected request counts: old=%d new=%d refresh=%d", oldReads.Load(), newReads.Load(), refreshes.Load())
	}
	if !app.hasActiveSession() || local.closeCalls != 0 || local.collectCalls != 0 {
		t.Fatal("login session was closed or credentials were collected during status recovery")
	}
}

func TestConcurrentAutomaticRefreshReusesOneRotatedDeviceSession(t *testing.T) {
	refreshStarted := make(chan struct{})
	releaseRefresh := make(chan struct{})
	var refreshes atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path != "/api/v1/public/desktop/auth/refresh" {
			writer.WriteHeader(http.StatusNotFound)
			return
		}
		refreshes.Add(1)
		close(refreshStarted)
		<-releaseRefresh
		writeWorkflowJSON(t, writer, api.RefreshResponse{
			AccessToken: "new-access", RefreshToken: "new-refresh", DeviceID: "test-device",
			AccessExpiresAt: time.Now().Add(time.Hour), RefreshExpiresAt: time.Now().Add(2 * time.Hour),
			User: auth.User{ID: 7},
		})
	}))
	defer server.Close()
	app := tokenRefreshTestApp(t, server.URL, &workflowSidecar{}, time.Now().Add(-time.Second))
	results := make(chan *api.Client, 2)
	errors := make(chan error, 2)
	for index := 0; index < 2; index++ {
		go func() {
			client, err := app.client()
			results <- client
			errors <- err
		}()
	}
	<-refreshStarted
	close(releaseRefresh)
	for index := 0; index < 2; index++ {
		if err := <-errors; err != nil {
			t.Fatal(err)
		}
		if client := <-results; client != app.api {
			t.Fatal("automatic refresh returned a different client")
		}
	}
	if refreshes.Load() != 1 {
		t.Fatalf("concurrent callers rotated refresh token %d times", refreshes.Load())
	}
}

func TestInvalidDeviceTokenWithoutRotationStopsLoginPollSafely(t *testing.T) {
	var reads atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		reads.Add(1)
		writer.WriteHeader(http.StatusUnauthorized)
		_, _ = writer.Write([]byte(`{"code":"invalid_device_token","error":"expired"}`))
	}))
	defer server.Close()
	local := &workflowSidecar{status: sidecar.Status{Status: "probing", PageReady: true}}
	app := tokenRefreshTestApp(t, server.URL, local, time.Now().Add(time.Hour))
	progress, err := app.PollSession("original-login-session")
	if progress != nil || err == nil || !strings.Contains(err.Error(), "已停止自动检测") || !strings.Contains(err.Error(), "未上传") {
		t.Fatalf("unrecoverable token error not made safe: progress=%+v err=%v", progress, err)
	}
	if reads.Load() != 2 || !app.hasActiveSession() || local.closeCalls != 0 || local.collectCalls != 0 {
		t.Fatal("unrecoverable status read changed the pending login session")
	}
}

func TestInvalidRefreshTokenStopsPendingLoginPollSafely(t *testing.T) {
	var statusReads atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path == "/api/v1/public/desktop/auth/refresh" {
			writer.WriteHeader(http.StatusUnauthorized)
			_, _ = writer.Write([]byte(`{"code":"invalid_device_token","error":"expired"}`))
			return
		}
		statusReads.Add(1)
		writer.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()
	local := &workflowSidecar{status: sidecar.Status{Status: "probing", PageReady: true}}
	app := tokenRefreshTestApp(t, server.URL, local, time.Now().Add(-time.Second))
	progress, err := app.PollSession("original-login-session")
	if progress != nil || err == nil || !strings.Contains(err.Error(), "已停止自动检测") {
		t.Fatalf("invalid refresh token left login poll ambiguous: progress=%+v err=%v", progress, err)
	}
	if statusReads.Load() != 0 || !app.hasActiveSession() || local.closeCalls != 0 {
		t.Fatal("invalid refresh token changed the pending login session")
	}
}
