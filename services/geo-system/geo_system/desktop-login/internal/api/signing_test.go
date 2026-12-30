package api

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestCanonicalRequestVector(t *testing.T) {
	canonical := canonicalRequest(
		"post",
		"/api/v1/desktop/login-sessions?x=1",
		[]byte(`{"kind":"metric"}`),
		1800000000,
		"AAECAwQFBgcICQoLDA0ODxAR",
		"secret-access-token",
	)
	want := "geo-desktop-request-v1\nPOST\n/api/v1/desktop/login-sessions?x=1\n" +
		"7bbb4d8a0c213d6ef56d357c38c17482a44895c964fe003e4449fcc0fc1792b5\n" +
		"1800000000\nAAECAwQFBgcICQoLDA0ODxAR\n" +
		"5964ad22c22eb5e8f08c414112e286a1c713db99210eea87d3f43524aac716cc"
	if string(canonical) != want {
		t.Fatalf("canonical mismatch\n got: %q\nwant: %q", canonical, want)
	}
}

func TestProtectedRequestCarriesClientVersion(t *testing.T) {
	seed := make([]byte, ed25519.SeedSize)
	signer := ed25519.NewKeyFromSeed(seed)
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Header.Get("X-Geo-Client-Version") != "0.1.0" || request.Header.Get("X-Geo-Signature") == "" {
			t.Errorf("missing signed client metadata: %+v", request.Header)
		}
		writer.Header().Set("Content-Type", "application/json")
		_, _ = writer.Write([]byte(`{"items":[]}`))
	}))
	defer server.Close()
	base, _ := url.Parse(server.URL)
	client := New(base)
	client.SetAccessToken("access")
	client.SetDeviceIdentity("device-1", signer)
	client.SetClientVersion("0.1.0")
	if _, err := client.Platforms(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestDryRunPublishConfigUsesSignedNativeRoute(t *testing.T) {
	signer := ed25519.NewKeyFromSeed(make([]byte, ed25519.SeedSize))
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodGet || request.URL.Path != "/api/v1/desktop/accounts/42/dry-run-publish-config" ||
			request.Header.Get("X-Geo-Signature") == "" || request.Header.Get("X-Geo-Client-Version") != "0.2.17" {
			t.Errorf("dry-run config route is not signed native API: %s %s", request.Method, request.URL.Path)
		}
		writer.Header().Set("Content-Type", "application/json")
		_, _ = writer.Write([]byte(`{"account_id":42,"platform_code":"lieju","extra_config":{"city_code":"10"},"sensitive_config":{"phone":"test-value"}}`))
	}))
	defer server.Close()
	base, _ := url.Parse(server.URL)
	client := New(base)
	client.SetAccessToken("access")
	client.SetDeviceIdentity("device-1", signer)
	client.SetClientVersion("0.2.17")
	response, err := client.DryRunPublishConfig(context.Background(), 42)
	if err != nil || response.AccountID != 42 || response.PlatformCode != "lieju" ||
		response.ExtraConfig["city_code"] != "10" || response.SensitiveConfig["phone"] != "test-value" {
		t.Fatalf("native dry-run config response invalid: %#v err=%v", response, err)
	}
}

func TestInternalPreSubmitPreflightUsesSignedNativeRoute(t *testing.T) {
	signer := ed25519.NewKeyFromSeed(make([]byte, ed25519.SeedSize))
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodPost || request.URL.Path != "/api/v1/desktop/accounts/42/internal-pre-submit-preflight" ||
			request.Header.Get("X-Geo-Signature") == "" {
			t.Errorf("preflight route is not signed native API: %s %s", request.Method, request.URL.Path)
		}
		writer.Header().Set("Content-Type", "application/json")
		_, _ = writer.Write([]byte(`{"status":"clear","reason":"clear","same_title_records":0,"active_sessions":0}`))
	}))
	defer server.Close()
	base, _ := url.Parse(server.URL)
	client := New(base)
	client.SetAccessToken("access")
	client.SetDeviceIdentity("device-1", signer)
	client.SetClientVersion("0.2.17")
	result, err := client.InternalPreSubmitPreflight(context.Background(), 42, InternalPreSubmitPreflightRequest{
		SessionID: "session-1", PlatformCode: "toutiao", SampleTitle: "sample",
	})
	if err != nil || result.Status != "clear" || result.Reason != "clear" {
		t.Fatalf("preflight response invalid: %#v err=%v", result, err)
	}
}

func TestClientDoesNotFollowSameOriginRedirect(t *testing.T) {
	reached := false
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path == "/redirect-target" {
			reached = true
			writer.WriteHeader(http.StatusOK)
			return
		}
		http.Redirect(writer, request, "/redirect-target", http.StatusTemporaryRedirect)
	}))
	defer server.Close()
	base, _ := url.Parse(server.URL)
	if _, err := New(base).Branding(context.Background()); err == nil {
		t.Fatal("redirect unexpectedly succeeded")
	}
	if reached {
		t.Fatal("client followed API redirect")
	}
}

func TestLogin404ExplainsServerUpgradeRequirement(t *testing.T) {
	server := httptest.NewServer(http.NotFoundHandler())
	defer server.Close()
	base, _ := url.Parse(server.URL)
	_, err := New(base).Login(context.Background(), LoginRequest{})
	if err == nil || !strings.Contains(err.Error(), "升级企业端服务") {
		t.Fatalf("unexpected login error: %v", err)
	}
}

func TestSignRequestVectorAndRefreshEmptyToken(t *testing.T) {
	seed, err := hex.DecodeString("000102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f")
	if err != nil {
		t.Fatal(err)
	}
	signer := ed25519.NewKeyFromSeed(seed)
	request, err := http.NewRequest(http.MethodPost, "https://tenant.example/api/v1/desktop/auth/refresh", nil)
	if err != nil {
		t.Fatal(err)
	}
	nonceBytes := []byte{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17}
	if err := signRequest(request, nil, "device-1", "", signer, time.Unix(1800000000, 0), bytes.NewReader(nonceBytes)); err != nil {
		t.Fatal(err)
	}
	if got := request.Header.Get("X-Geo-Device-Id"); got != "device-1" {
		t.Fatalf("device header=%q", got)
	}
	if got := request.Header.Get("X-Geo-Nonce"); got != base64.RawURLEncoding.EncodeToString(nonceBytes) {
		t.Fatalf("nonce=%q", got)
	}
	const wantSignature = "5JPXJM99cKM2LYuIBBovrof2G2RNgC0VYx7u1GTkbPYwUmGdmN5Cp6uaqHeCbyx2k4PW7iIZDxvh_mlPZkjpBA"
	if got := request.Header.Get("X-Geo-Signature"); got != wantSignature {
		t.Fatalf("signature=%q want=%q", got, wantSignature)
	}
}
