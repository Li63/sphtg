package api

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestBundleV2JSONMatchesServerValidationShape(t *testing.T) {
	bundle := BundleV2{
		SchemaVersion: 2, Domain: "zhihu.com", PrimaryOrigin: "https://www.zhihu.com",
		Cookies: []CookieV2{
			{Name: "z_c0", Value: "dummy", Domain: ".zhihu.com", Path: "/", Secure: true,
				HTTPOnly: true, Expires: 1900000000, SameSite: "Lax"},
			{Name: "sid", Value: "x"},
		},
		Origins: []OriginStorage{}, CapturedAt: time.Date(2026, 12, 3, 8, 0, 0, 0, time.UTC),
		RuleVersion: "rule-7",
	}
	got, err := json.Marshal(bundle)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"schema_version":2,"domain":"zhihu.com","primary_origin":"https://www.zhihu.com","cookies":[{"name":"z_c0","value":"dummy","domain":".zhihu.com","path":"/","secure":true,"http_only":true,"expires":1900000000,"same_site":"Lax"},{"name":"sid","value":"x"}],"origins":[],"captured_at":"2026-12-03T08:00:00Z","rule_version":"rule-7"}`
	if string(got) != want {
		t.Fatalf("desktop bundle JSON diverged from server digest contract:\n got %s\nwant %s", got, want)
	}
}

func TestDecodeErrorPreservesTypedAPICode(t *testing.T) {
	err := decodeError(http.StatusConflict, []byte(`{"code":"publish_lease_conflict","error":"lease lost"}`))
	var responseErr *ResponseError
	if !errors.As(err, &responseErr) {
		t.Fatalf("API error lost its concrete type: %T %v", err, err)
	}
	if responseErr.Code != "publish_lease_conflict" || responseErr.StatusCode != http.StatusConflict {
		t.Fatalf("API error metadata mismatch: %+v", responseErr)
	}
}

func TestFailPublishTaskPreservesSanitizedFailureStage(t *testing.T) {
	client, closeServer := authenticatedTestClient(t, func(writer http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodPost || request.URL.Path != "/api/v1/desktop/publish-tasks/18/fail" {
			t.Errorf("unexpected request: %s %s", request.Method, request.URL.Path)
		}
		var event PublishTaskEvent
		if err := json.NewDecoder(request.Body).Decode(&event); err != nil {
			t.Fatal(err)
		}
		var payload map[string]any
		if err := json.Unmarshal(event.Payload, &payload); err != nil {
			t.Fatal(err)
		}
		if payload["failureStage"] != "baseline_capture" || payload["code"] != "desktop_storage_baseline_failed" ||
			payload["message"] != "无法校验平台账号本地登录态，Agent 已保持暂停" {
			t.Fatalf("failure payload lost classification: %#v", payload)
		}
		writer.Header().Set("Content-Type", "application/json")
		_, _ = writer.Write([]byte(`{"ok":true}`))
	})
	defer closeServer()

	event := PublishTaskEvent{AttemptID: "attempt", LeaseID: "lease", EventSequence: 3,
		Payload: json.RawMessage(`{"failureStage":"baseline_capture"}`)}
	if err := client.FailPublishTask(context.Background(), 18, event,
		"desktop_storage_baseline_failed", "无法校验平台账号本地登录态，Agent 已保持暂停"); err != nil {
		t.Fatal(err)
	}
}

func authenticatedTestClient(t *testing.T, handler http.HandlerFunc) (*Client, func()) {
	t.Helper()
	server := httptest.NewServer(handler)
	base, err := url.Parse(server.URL)
	if err != nil {
		server.Close()
		t.Fatal(err)
	}
	client := New(base)
	client.SetAccessToken("access")
	client.SetDeviceIdentity("device", ed25519.NewKeyFromSeed(make([]byte, ed25519.SeedSize)))
	return client, server.Close
}

func TestOpenAccountUsesSignedNativeOnlyEndpoint(t *testing.T) {
	client, closeServer := authenticatedTestClient(t, func(writer http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodPost || request.URL.Path != "/api/v1/desktop/accounts/42/open-sessions" {
			t.Errorf("unexpected request: %s %s", request.Method, request.URL.Path)
		}
		if request.Header.Get("X-Geo-Signature") == "" || request.Header.Get("Cache-Control") != "no-store" {
			t.Error("sensitive open request is not signed/no-store")
		}
		var body OpenAccountRequest
		if err := json.NewDecoder(request.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		if body.Kind != "metric" || body.ClientRequestID != "request-1" {
			t.Errorf("unexpected body: %+v", body)
		}
		writer.Header().Set("Content-Type", "application/json")
		_, _ = writer.Write([]byte(`{"id":"session-1","status":"waiting_credentials","manifest":{"kind":"metric","platform_code":"demo","name":"Demo","login_url":"https://app.example/login","home_url":"https://app.example/home","allowed_origins":["https://app.example"],"bundle_schema_version":2},"bundle":{"schema_version":2,"primary_origin":"https://app.example","cookies":[],"origins":[]}}`))
	})
	defer closeServer()
	response, err := client.OpenAccount(context.Background(), 42, OpenAccountRequest{ClientRequestID: "request-1", Kind: "metric"})
	if err != nil {
		t.Fatal(err)
	}
	if response.ID != "session-1" || response.Bundle.SchemaVersion != 2 || response.Manifest.HomeURL == "" {
		t.Fatalf("unexpected response: %+v", response)
	}
}

func TestLocalAccountCheckUsesSignedTwoStageEndpoints(t *testing.T) {
	requests := make(chan string, 2)
	client, closeServer := authenticatedTestClient(t, func(writer http.ResponseWriter, request *http.Request) {
		if request.Header.Get("X-Geo-Signature") == "" || request.Header.Get("Cache-Control") != "no-store" {
			t.Error("local check request is not signed/no-store")
		}
		requests <- request.URL.Path
		writer.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(request.URL.Path, "/complete") {
			var body CompleteLocalCheckRequest
			if err := json.NewDecoder(request.Body).Decode(&body); err != nil {
				t.Error(err)
			}
			if body.Outcome != "healthy" || len(body.BundleSHA256) != 64 || body.RuleVersion != "rule-7" {
				t.Errorf("unexpected completion evidence: %+v", body)
			}
			_, _ = writer.Write([]byte(`{"id":42,"kind":"metric","platform_code":"demo","account_name":"Demo","status":"healthy"}`))
			return
		}
		_, _ = writer.Write([]byte(`{"id":"check-1","status":"waiting_credentials","manifest":{"kind":"metric","platform_code":"demo","name":"Demo","login_url":"https://app.example/login","home_url":"https://app.example/home","allowed_origins":["https://app.example"],"bundle_schema_version":2,"rule_version":"rule-7"},"network_route":{"mode":"local","status":"ready","requires_tunnel":false},"bundle":{"schema_version":2,"domain":"app.example","primary_origin":"https://app.example","cookies":[],"origins":[],"captured_at":"2030-01-01T00:00:00Z"}}`))
	})
	defer closeServer()
	session, err := client.CreateAccountCheckSession(context.Background(), 42, OpenAccountRequest{ClientRequestID: "request-1", Kind: "metric"})
	if err != nil {
		t.Fatal(err)
	}
	if session.NetworkRoute.Mode != "local" || session.NetworkRoute.RequiresTunnel {
		t.Fatalf("unexpected network route: %+v", session.NetworkRoute)
	}
	_, err = client.CompleteAccountCheckSession(context.Background(), 42, session.ID, CompleteLocalCheckRequest{
		Outcome: "healthy", CheckedAt: time.Now().UTC(), BundleSHA256: strings.Repeat("a", 64), RuleVersion: "rule-7",
	})
	if err != nil {
		t.Fatal(err)
	}
	if first, second := <-requests, <-requests; first != "/api/v1/desktop/accounts/42/check-sessions" ||
		second != "/api/v1/desktop/accounts/42/check-sessions/check-1/complete" {
		t.Fatalf("unexpected check paths: %q %q", first, second)
	}
}

func TestAccountManagementRequestShapes(t *testing.T) {
	requests := make(chan *http.Request, 3)
	client, closeServer := authenticatedTestClient(t, func(writer http.ResponseWriter, request *http.Request) {
		requests <- request.Clone(context.Background())
		writer.Header().Set("Content-Type", "application/json")
		if request.Method != http.MethodDelete {
			_, _ = writer.Write([]byte(`{"id":7,"kind":"selfmedia","account_name":"renamed"}`))
		}
	})
	defer closeServer()
	if _, err := client.CheckAccount(context.Background(), 7, "selfmedia"); err != nil {
		t.Fatal(err)
	}
	if _, err := client.RenameAccount(context.Background(), 7, RenameAccountRequest{Kind: "selfmedia", AccountName: "renamed"}); err != nil {
		t.Fatal(err)
	}
	if err := client.DeleteAccount(context.Background(), 7, "selfmedia"); err != nil {
		t.Fatal(err)
	}

	check, rename, deleteRequest := <-requests, <-requests, <-requests
	if check.Method != http.MethodPost || check.URL.Path != "/api/v1/desktop/accounts/7/check" {
		t.Fatalf("bad check: %s %s", check.Method, check.URL)
	}
	if rename.Method != http.MethodPut || rename.URL.Path != "/api/v1/desktop/accounts/7/name" {
		t.Fatalf("bad rename: %s %s", rename.Method, rename.URL)
	}
	if deleteRequest.Method != http.MethodDelete || deleteRequest.URL.Query().Get("kind") != "selfmedia" {
		t.Fatalf("bad delete: %s %s", deleteRequest.Method, deleteRequest.URL)
	}
}

func TestEgressTokenUsesSignedNativeOnlyEndpoint(t *testing.T) {
	client, closeServer := authenticatedTestClient(t, func(writer http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodPost || request.URL.Path != "/api/v1/desktop/login-sessions/session-1/egress-token" {
			t.Errorf("unexpected request: %s %s", request.Method, request.URL.Path)
		}
		if request.Header.Get("X-Geo-Signature") == "" || request.Header.Get("Cache-Control") != "no-store" {
			t.Error("egress token request is not signed/no-store")
		}
		writer.Header().Set("Content-Type", "application/json")
		_, _ = writer.Write([]byte(`{"token":"short-lived-secret","ws_url":"/api/v1/desktop/egress/session-1/ws","expires_at":"2030-01-01T00:00:00Z"}`))
	})
	defer closeServer()

	response, err := client.EgressToken(context.Background(), "session-1")
	if err != nil {
		t.Fatal(err)
	}
	if response.Token == "" || !strings.HasPrefix(response.WSURL, "ws://127.0.0.1:") || response.ExpiresAt.IsZero() {
		t.Fatalf("unexpected response: %+v", response)
	}
}

func TestEgressTokenRejectsCrossOriginWebSocket(t *testing.T) {
	client, closeServer := authenticatedTestClient(t, func(writer http.ResponseWriter, _ *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		_, _ = writer.Write([]byte(`{"token":"secret","ws_url":"wss://evil.example/ws","expires_at":"2030-01-01T00:00:00Z"}`))
	})
	defer closeServer()
	if _, err := client.EgressToken(context.Background(), "session-1"); err == nil {
		t.Fatal("cross-origin websocket URL accepted")
	}
}

func TestPendingAndConfirmCandidateUseSignedNativeEndpoints(t *testing.T) {
	requests := make(chan *http.Request, 2)
	client, closeServer := authenticatedTestClient(t, func(writer http.ResponseWriter, request *http.Request) {
		requests <- request.Clone(context.Background())
		if request.Header.Get("X-Geo-Signature") == "" || request.Header.Get("Cache-Control") != "no-store" {
			t.Error("pending candidate request is not signed/no-store")
		}
		writer.Header().Set("Content-Type", "application/json")
		if request.Method == http.MethodGet {
			_, _ = writer.Write([]byte(`{"item":{"id":"pending-1","status":"confirmation_required","mode":"relogin","target_account_id":42,"account_name":"shared","is_public_pool":true,"expires_at":"2030-01-01T00:00:00Z","manifest":{"kind":"metric","platform_code":"doubao","bundle_schema_version":2}}}`))
			return
		}
		_, _ = writer.Write([]byte(`{"id":"pending-1","status":"success","result_account_id":42,"expires_at":"2030-01-01T00:00:00Z"}`))
	})
	defer closeServer()

	pending, err := client.PendingSession(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if pending == nil || pending.ID != "pending-1" || !pending.IsPublicPool || pending.TargetAccountID != 42 {
		t.Fatalf("unexpected pending session: %+v", pending)
	}
	confirmed, err := client.ConfirmCandidate(context.Background(), "pending-1")
	if err != nil {
		t.Fatal(err)
	}
	if confirmed.Status != "success" || confirmed.ResultAccountID != 42 {
		t.Fatalf("unexpected confirmation response: %+v", confirmed)
	}

	pendingRequest, confirmRequest := <-requests, <-requests
	if pendingRequest.Method != http.MethodGet || pendingRequest.URL.Path != "/api/v1/desktop/login-sessions/pending" {
		t.Fatalf("bad pending request: %s %s", pendingRequest.Method, pendingRequest.URL)
	}
	if confirmRequest.Method != http.MethodPost || confirmRequest.URL.Path != "/api/v1/desktop/login-sessions/pending-1/confirm-candidate" {
		t.Fatalf("bad confirm request: %s %s", confirmRequest.Method, confirmRequest.URL)
	}
}

func TestPendingSessionAcceptsNullItem(t *testing.T) {
	client, closeServer := authenticatedTestClient(t, func(writer http.ResponseWriter, _ *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		_, _ = writer.Write([]byte(`{"item":null}`))
	})
	defer closeServer()
	pending, err := client.PendingSession(context.Background())
	if err != nil || pending != nil {
		t.Fatalf("pending=%+v err=%v", pending, err)
	}
}

func TestDownloadPublishAssetStreamsAndVerifiesDigest(t *testing.T) {
	payload := bytes.Repeat([]byte("asset-block-"), 4096)
	digest := sha256.Sum256(payload)
	client, closeServer := authenticatedTestClient(t, func(writer http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodGet || request.URL.Path != "/api/v1/desktop/publish-tasks/42/assets/cover" {
			t.Errorf("unexpected request: %s %s", request.Method, request.URL.Path)
		}
		if request.Header.Get("X-Geo-Signature") == "" || request.Header.Get("Cache-Control") != "no-store" {
			t.Error("asset request is not signed/no-store")
		}
		writer.Header().Set("Content-Type", "image/png")
		writer.Header().Set("X-Geo-Asset-SHA256", hex.EncodeToString(digest[:]))
		_, _ = writer.Write(payload)
	})
	defer closeServer()

	var output bytes.Buffer
	asset, err := client.DownloadPublishAsset(context.Background(), 42, "cover", &output, int64(len(payload)))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(output.Bytes(), payload) || asset.Size != int64(len(payload)) || asset.SHA256 != hex.EncodeToString(digest[:]) {
		t.Fatalf("unexpected streamed asset: size=%d digest=%q", asset.Size, asset.SHA256)
	}
}

func TestDownloadPublishAssetRejectsOversizeAndDigestMismatch(t *testing.T) {
	tests := []struct {
		name   string
		body   []byte
		header string
		limit  int64
		match  string
	}{
		{name: "oversize", body: []byte("12345"), header: strings.Repeat("0", 64), limit: 4, match: "超过大小限制"},
		{name: "digest", body: []byte("1234"), header: strings.Repeat("0", 64), limit: 4, match: "SHA-256"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			client, closeServer := authenticatedTestClient(t, func(writer http.ResponseWriter, _ *http.Request) {
				writer.Header().Set("X-Geo-Asset-SHA256", test.header)
				_, _ = writer.Write(test.body)
			})
			defer closeServer()
			var output bytes.Buffer
			_, err := client.DownloadPublishAsset(context.Background(), 42, "cover", &output, test.limit)
			if err == nil || !strings.Contains(err.Error(), test.match) {
				t.Fatalf("error=%v want %q", err, test.match)
			}
		})
	}
}
