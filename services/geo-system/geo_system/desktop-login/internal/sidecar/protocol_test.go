package sidecar

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/yuanxujie/geo-system/desktop-login/internal/api"
)

func TestBundleAPIConversionMirrorsPrimaryOrigin(t *testing.T) {
	bundle := BundleV2{
		SchemaVersion: 2,
		PrimaryOrigin: "https://app.example.com",
		Cookies:       []CookieV2{{Name: "session", Value: "secret", Domain: ".example.com", HTTPOnly: true}},
		Origins: []OriginStorage{{
			Origin: "https://app.example.com", LocalStorage: map[string]string{"token": "abc"},
		}},
	}
	converted := bundle.API()
	if converted.SchemaVersion != 2 || !converted.Cookies[0].HTTPOnly {
		t.Fatalf("cookie conversion failed: %+v", converted)
	}
	if converted.LocalStorage["token"] != "abc" {
		t.Fatalf("primary storage not mirrored: %+v", converted)
	}
	bundle.Origins[0].LocalStorage["token"] = "changed"
	if converted.LocalStorage["token"] != "abc" {
		t.Fatal("conversion retained mutable source map")
	}
	_ = api.BundleV2(converted)
}

func TestProtocolMatchesDesktopStdio(t *testing.T) {
	encoded, err := json.Marshal(request{JSONRPC: "2.0", ID: 7, Method: "open", Params: OpenParams{
		SessionID: "12", Kind: "selfmedia", PlatformCode: "demo", LoginURL: "https://login.example.com",
		AllowedOrigins: []string{"https://login.example.com"}, BundleSchemaVersion: 2, RuleVersion: "test-v1",
	}})
	if err != nil {
		t.Fatal(err)
	}
	const want = `{"jsonrpc":"2.0","id":7,"method":"open","params":{"sessionId":"12","kind":"selfmedia","platformCode":"demo","loginUrl":"https://login.example.com","allowedOrigins":["https://login.example.com"],"bundleSchemaVersion":2,"ruleVersion":"test-v1"}}`
	if string(encoded) != want {
		t.Fatalf("request=%s", encoded)
	}

	var result response
	if err := json.Unmarshal([]byte(`{"jsonrpc":"2.0","id":7,"error":{"code":-32602,"message":"bad","data":{"code":"invalid_params"}}}`), &result); err != nil {
		t.Fatal(err)
	}
	if result.Error == nil || result.Error.Code != -32602 || result.Error.Data.Code != "invalid_params" {
		t.Fatalf("unexpected protocol error: %+v", result.Error)
	}
}

func TestBundleAPIInfersPrimaryOriginAndPartitionKey(t *testing.T) {
	var bundle BundleV2
	raw := []byte(`{"schemaVersion":2,"domain":"app.example.com","cookies":[{"name":"p","value":"x","domain":"app.example.com","partitionKey":{"topLevelSite":"https://app.example.com"}}],"origins":[{"origin":"https://app.example.com"}]}`)
	if err := json.Unmarshal(raw, &bundle); err != nil {
		t.Fatal(err)
	}
	converted := bundle.API()
	if converted.PrimaryOrigin != "https://app.example.com" || converted.Cookies[0].PartitionKey != "https://app.example.com" {
		t.Fatalf("conversion mismatch: %+v", converted)
	}
}

func TestOpenAuthenticatedProtocolCarriesNativeBundle(t *testing.T) {
	params := OpenAuthenticatedParams{
		OpenParams: OpenParams{
			SessionID: "session-1", PlatformCode: "demo", LoginURL: "https://login.example.com",
			AllowedOrigins:      []string{"https://login.example.com", "https://app.example.com"},
			BundleSchemaVersion: 2, RuleVersion: "rule-1",
			ProxyURL: "http://native-user:native-password@127.0.0.1:43123",
		},
		HomeURL: "https://app.example.com/home",
		Bundle: BundleV2{
			SchemaVersion: 2, PrimaryOrigin: "https://app.example.com",
			Cookies: []CookieV2{{Name: "session", Value: "secret", Domain: ".example.com"}},
		},
	}
	encoded, err := json.Marshal(request{JSONRPC: "2.0", ID: 8, Method: "openAuthenticated", Params: params})
	if err != nil {
		t.Fatal(err)
	}
	var raw map[string]any
	if err := json.Unmarshal(encoded, &raw); err != nil {
		t.Fatal(err)
	}
	got := raw["params"].(map[string]any)
	if got["homeUrl"] != params.HomeURL || got["loginUrl"] != params.LoginURL {
		t.Fatalf("authenticated open metadata missing: %s", encoded)
	}
	if got["proxyUrl"] != params.ProxyURL {
		t.Fatalf("native loopback proxy missing: %s", encoded)
	}
	bundle := got["bundle"].(map[string]any)
	if bundle["schemaVersion"] != float64(2) || len(bundle["cookies"].([]any)) != 1 {
		t.Fatalf("authenticated bundle missing: %s", encoded)
	}
}

func TestPublishStatusEventProtocolUsesCamelCaseAndOccurrenceTime(t *testing.T) {
	const raw = `{
		"sessionId":"attempt-1","status":"running","controlMode":"human_active",
		"currentAgent":"PublishCoordinator","currentStep":"人工操作中","progressPercent":30,
		"events":[{
			"sequence":4,"agentName":"PublishCoordinator","eventType":"human_activity",
			"controlMode":"human_active","currentStep":"人工操作中","progressPercent":30,
			"payload":{"type":"keydown"},"occurredAt":"2026-10-08T10:20:30.123Z"
		}],
		"result":{"url":"https://example.test/post/7","previewUrl":"https://example.test/preview/7",
			"platformPostId":"post-7","publishedAt":"2026-10-08T10:20:30Z","errorCode":"","errorDetail":""}
	}`
	var status PublishStatus
	if err := json.Unmarshal([]byte(raw), &status); err != nil {
		t.Fatal(err)
	}
	if len(status.Events) != 1 {
		t.Fatalf("events=%+v", status.Events)
	}
	event := status.Events[0]
	if event.Sequence != 4 || event.AgentName != "PublishCoordinator" || event.EventType != "human_activity" ||
		event.ControlMode != "human_active" || event.CurrentStep != "人工操作中" || event.Progress != 30 ||
		event.OccurredAt.IsZero() || event.Payload["type"] != "keydown" {
		t.Fatalf("event protocol mismatch: %+v", event)
	}
	if status.Result == nil || status.Result.PlatformPostID != "post-7" ||
		status.Result.PreviewURL != "https://example.test/preview/7" || status.Result.PublishedAt == "" {
		t.Fatalf("result protocol mismatch: %+v", status.Result)
	}
}

func TestPublishStartProtocolCarriesChallengeAndOptionalDryRun(t *testing.T) {
	encoded, err := json.Marshal(PublishStartParams{
		SessionID: "attempt-1", PlatformCode: "demo", TaskChallenge: "challenge-1", DryRun: true,
		HumanControlMode: "parallel",
		Account:          PublishAccount{ID: 7, PlatformSubjectHash: "bound-hash"}, Article: PublishArticle{ID: 9},
	})
	if err != nil {
		t.Fatal(err)
	}
	var params map[string]any
	if err := json.Unmarshal(encoded, &params); err != nil {
		t.Fatal(err)
	}
	if params["taskChallenge"] != "challenge-1" || params["dryRun"] != true || params["humanControlMode"] != "parallel" {
		t.Fatalf("publishStart safety parameters missing: %s", encoded)
	}
	account, ok := params["account"].(map[string]any)
	if !ok || account["platform_subject_hash"] != "bound-hash" {
		t.Fatal("publishStart account lost its server-bound subject hash")
	}
	production, err := json.Marshal(PublishStartParams{SessionID: "attempt-2", TaskChallenge: "challenge-2"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(production), "dryRun") {
		t.Fatalf("dryRun must remain opt-in: %s", production)
	}
}

func TestBundleFromAPIRoundTripDoesNotAliasStorage(t *testing.T) {
	source := api.BundleV2{
		SchemaVersion: 2, PrimaryOrigin: "https://app.example.com",
		Cookies: []api.CookieV2{{Name: "session", Value: "secret", Domain: ".example.com", HTTPOnly: true}},
		Origins: []api.OriginStorage{{Origin: "https://app.example.com", LocalStorage: map[string]string{"token": "value"}}},
	}
	converted := BundleFromAPI(source)
	source.Origins[0].LocalStorage["token"] = "changed"
	if converted.Origins[0].LocalStorage["token"] != "value" {
		t.Fatal("sidecar bundle retained mutable API storage")
	}
	roundTrip := converted.API()
	if roundTrip.Cookies[0].Value != "secret" || roundTrip.LocalStorage["token"] != "value" {
		t.Fatalf("bundle round trip mismatch: %+v", roundTrip)
	}
}

func TestBundleFromAPINormalizesLegacyNilCollections(t *testing.T) {
	converted := BundleFromAPI(api.BundleV2{
		Domain:  "mp.sohu.com",
		Cookies: []api.CookieV2{{Name: "session", Value: "secret", Domain: ".sohu.com"}},
	})
	if converted.SchemaVersion != 2 {
		t.Fatalf("legacy schema version=%d, want 2", converted.SchemaVersion)
	}
	if converted.Cookies == nil || converted.Origins == nil {
		t.Fatalf("legacy collections were not canonicalized: cookies=%#v origins=%#v", converted.Cookies, converted.Origins)
	}
	raw, err := json.Marshal(converted)
	if err != nil {
		t.Fatal(err)
	}
	var payload map[string]any
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatal(err)
	}
	if _, ok := payload["origins"].([]any); !ok {
		t.Fatalf("origins must be a JSON array, got %s", raw)
	}
}

func TestCollectResultIncompleteDoesNotParseUnusedBundleTime(t *testing.T) {
	for _, raw := range []string{
		`{"complete":false,"missing":["platform_subject"],"bundle":{"capturedAt":""},"checkedAt":""}`,
		`{"complete":false,"missing":["auth_cookie"],"bundle":{"capturedAt":""},"checkedAt":null}`,
	} {
		result, err := decodeCollectResult(json.RawMessage(raw))
		if err != nil || result.Complete || len(result.Missing) != 1 || !result.CheckedAt.IsZero() || !result.Bundle.CapturedAt.IsZero() {
			t.Fatalf("incomplete collection should remain retryable: result=%+v err=%v", result, err)
		}
	}
}

func TestCollectResultCompleteRequiresValidTimestamps(t *testing.T) {
	const invalid = `{"complete":true,"loggedIn":true,"bundle":{"capturedAt":""},"checkedAt":"2026-12-03T00:00:00Z"}`
	if _, err := decodeCollectResult(json.RawMessage(invalid)); err == nil {
		t.Fatal("complete credentials accepted an empty capture time")
	}
	const valid = `{"complete":true,"loggedIn":true,"bundle":{"capturedAt":"2026-12-03T00:00:00Z"},"checkedAt":"2026-12-03T00:00:01Z"}`
	result, err := decodeCollectResult(json.RawMessage(valid))
	if err != nil || result == nil || !result.Complete || result.CheckedAt.IsZero() || result.Bundle.CapturedAt.IsZero() {
		t.Fatalf("valid complete collection rejected: result=%+v err=%v", result, err)
	}
}
