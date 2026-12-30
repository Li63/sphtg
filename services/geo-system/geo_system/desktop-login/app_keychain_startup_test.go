package main

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yuanxujie/geo-system/desktop-login/internal/api"
	"github.com/yuanxujie/geo-system/desktop-login/internal/identity"
	"github.com/yuanxujie/geo-system/desktop-login/internal/securestore"
)

type waitingIdentityStore struct {
	securestore.Store
	entered chan struct{}
	release chan struct{}
	once    sync.Once
	reads   atomic.Int32
}

func (s *waitingIdentityStore) Get(name string) ([]byte, error) {
	s.reads.Add(1)
	s.once.Do(func() {
		close(s.entered)
		<-s.release
	})
	return s.Store.Get(name)
}

func waitForDeviceSecurity(t *testing.T, app *App, wanted string) {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if app.DeviceSecurityState().Status == wanted {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("device security remained %q; wanted %q", app.DeviceSecurityState().Status, wanted)
}

func TestKeychainWaitDoesNotBlockWindowOrPermitAuthentication(t *testing.T) {
	store := &waitingIdentityStore{
		Store: securestore.NewEphemeralForTesting(), entered: make(chan struct{}), release: make(chan struct{}),
	}
	var released sync.Once
	release := func() { released.Do(func() { close(store.release) }) }
	defer release()
	app := &App{store: store, identityState: "waiting_for_keychain"}
	app.Startup(context.Background())
	if desktopApplicationOptions(app).OnDomReady == nil {
		t.Fatal("window has no DOM-ready identity initializer")
	}
	returned := make(chan struct{})
	go func() { app.DomReady(context.Background()); close(returned) }()
	select {
	case <-returned:
	case <-time.After(200 * time.Millisecond):
		t.Fatal("DOM-ready callback blocked on the secure store")
	}
	select {
	case <-store.entered:
	case <-time.After(time.Second):
		t.Fatal("device identity read did not start")
	}
	app.DomReady(context.Background())
	if got := app.DeviceSecurityState().Status; got != "waiting_for_keychain" {
		t.Fatalf("pending authorization status=%q", got)
	}
	if _, err := app.Login(LoginInput{Email: "user@example.test", Password: "test-password"}); err == nil || !strings.Contains(err.Error(), "设备密钥授权") {
		t.Fatalf("login was not blocked while identity unavailable: %v", err)
	}
	if _, err := app.Restore(); err == nil || !strings.Contains(err.Error(), "设备密钥授权") {
		t.Fatalf("restore was not blocked before reading stored credentials: %v", err)
	}
	base := &url.URL{Scheme: "https", Host: "example.test"}
	app.api, app.origin = api.New(base), base
	if _, err := app.client(); err == nil || !strings.Contains(err.Error(), "设备密钥授权") {
		t.Fatalf("authenticated client path was not blocked while identity unavailable: %v", err)
	}
	if got := store.reads.Load(); got != 1 {
		t.Fatalf("pending authorization triggered %d secure-store reads", got)
	}
	release()
	waitForDeviceSecurity(t, app, "ready")
	if app.identity == nil {
		t.Fatal("device identity was not installed after authorization")
	}
}

type failingIdentityStore struct{ securestore.Store }

func (s failingIdentityStore) Get(string) ([]byte, error) {
	return nil, errors.New("private-key-material-must-stay-private")
}

func TestDeviceSecurityErrorDoesNotExposeStoreDetails(t *testing.T) {
	app := &App{store: failingIdentityStore{securestore.NewEphemeralForTesting()}, identityState: "waiting_for_keychain"}
	app.DomReady(context.Background())
	waitForDeviceSecurity(t, app, "unavailable")
	if _, err := app.deviceIdentity(); err == nil || strings.Contains(err.Error(), "private-key-material") {
		t.Fatalf("store failure detail leaked: %v", err)
	}
}

func TestRestoreReportsKeychainReadWhileStoreIsWaiting(t *testing.T) {
	store := &waitingIdentityStore{
		Store: securestore.NewEphemeralForTesting(), entered: make(chan struct{}), release: make(chan struct{}),
	}
	app := &App{store: store, identity: &identity.Identity{}}
	finished := make(chan error, 1)
	go func() { _, err := app.Restore(); finished <- err }()
	select {
	case <-store.entered:
	case <-time.After(time.Second):
		close(store.release)
		t.Fatal("restore did not reach secure-store read")
	}
	if got := app.RestoreProgress().Stage; got != "reading_session" {
		close(store.release)
		t.Fatalf("restore stage=%q, want reading_session", got)
	}
	close(store.release)
	select {
	case err := <-finished:
		if err == nil || !strings.Contains(err.Error(), "没有可恢复的设备会话") {
			t.Fatalf("restore error=%v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("restore did not return after secure-store read")
	}
}
