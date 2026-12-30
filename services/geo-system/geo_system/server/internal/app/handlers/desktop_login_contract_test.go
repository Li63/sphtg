package handlers

import (
	"context"
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/yuanxujie/geo-system/internal/domain/desktoplogin"
	metricrule "github.com/yuanxujie/geo-system/internal/domain/metric/rule"
)

type desktopPlatformContract struct {
	Schema    string                `json:"schema"`
	SelfMedia []desktopPlatformCase `json:"selfmedia"`
	Metric    []desktopPlatformCase `json:"metric"`
}

type desktopPlatformCase struct {
	Code      string `json:"code"`
	Detection string `json:"detection"`
}

func TestDesktopManifestContractMatrix(t *testing.T) {
	contract := loadDesktopPlatformContract(t)
	if len(contract.SelfMedia) != 20 || len(contract.Metric) != 8 {
		t.Fatalf("unexpected contract size: selfmedia=%d metric=%d", len(contract.SelfMedia), len(contract.Metric))
	}

	handler := &DesktopLoginHandler{}
	selfMedia, err := handler.manifests(context.Background(), 0, desktoplogin.KindSelfMedia)
	if err != nil {
		t.Fatalf("build selfmedia manifests: %v", err)
	}
	metric := builtinMetricDesktopManifests(handler)
	assertDesktopManifestContract(t, desktoplogin.KindSelfMedia, contract.SelfMedia, selfMedia)
	assertDesktopManifestContract(t, desktoplogin.KindMetric, contract.Metric, metric)

	exportPath := strings.TrimSpace(os.Getenv("GEO_DESKTOP_MANIFEST_EXPORT"))
	if exportPath == "" {
		return
	}
	payload := struct {
		Schema    string                          `json:"schema"`
		Manifests []desktoplogin.PlatformManifest `json:"manifests"`
	}{Schema: "geo/desktop-login-manifests@1", Manifests: append(selfMedia, metric...)}
	raw, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		t.Fatalf("marshal desktop manifest export: %v", err)
	}
	if err := os.WriteFile(exportPath, append(raw, '\n'), 0o600); err != nil {
		t.Fatalf("write desktop manifest export: %v", err)
	}
}

func loadDesktopPlatformContract(t *testing.T) desktopPlatformContract {
	t.Helper()
	_, currentFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("resolve desktop contract test path")
	}
	path := filepath.Join(filepath.Dir(currentFile), "..", "..", "..", "..", "..", "contracts", "desktop-login-platform-cases.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read desktop platform contract: %v", err)
	}
	var contract desktopPlatformContract
	if err := json.Unmarshal(raw, &contract); err != nil {
		t.Fatalf("decode desktop platform contract: %v", err)
	}
	if contract.Schema != "geo/desktop-login-platform-cases@1" {
		t.Fatalf("unexpected desktop platform contract schema %q", contract.Schema)
	}
	return contract
}

func builtinMetricDesktopManifests(handler *DesktopLoginHandler) []desktoplogin.PlatformManifest {
	rules := metricrule.BuiltinRules()
	items := make([]desktoplogin.PlatformManifest, 0, len(rules))
	for i := range rules {
		rule := &rules[i]
		manifest := handler.makeManifest(
			desktoplogin.KindMetric,
			rule.PlatformCode,
			rule.PlatformName,
			rule.LoginURL,
			rule.HomeURL,
			rule.UpdatedAt.UTC().Format(time.RFC3339Nano),
		)
		manifest.CanCreate = rule.Enabled == 1
		manifest.LoginRule = desktopMetricLoginRule(rule)
		items = append(items, manifest)
	}
	return items
}

func assertDesktopManifestContract(t *testing.T, kind string, cases []desktopPlatformCase, manifests []desktoplogin.PlatformManifest) {
	t.Helper()
	expected := make(map[string]string, len(cases))
	for _, item := range cases {
		if item.Code == "" || expected[item.Code] != "" {
			t.Fatalf("%s contract contains an empty or duplicate platform code %q", kind, item.Code)
		}
		expected[item.Code] = item.Detection
	}
	if len(manifests) != len(expected) {
		t.Fatalf("%s manifest count=%d, want %d", kind, len(manifests), len(expected))
	}

	seen := make(map[string]bool, len(manifests))
	for _, manifest := range manifests {
		wantDetection, ok := expected[manifest.PlatformCode]
		if !ok {
			t.Errorf("%s unexpected platform %q", kind, manifest.PlatformCode)
			continue
		}
		if seen[manifest.PlatformCode] {
			t.Errorf("%s duplicate manifest %q", kind, manifest.PlatformCode)
			continue
		}
		seen[manifest.PlatformCode] = true
		if manifest.Kind != kind || !manifest.CanCreate {
			t.Errorf("%s/%s has invalid kind or create flag: %+v", kind, manifest.PlatformCode, manifest)
		}
		assertDesktopManifestURLs(t, manifest)
		gotDetection := desktopManifestDetectionMode(manifest)
		if gotDetection != wantDetection {
			t.Errorf("%s/%s detection=%q, want %q", kind, manifest.PlatformCode, gotDetection, wantDetection)
		}
		if gotDetection == "login_rule" {
			assertReadOnlyDesktopLoginRule(t, manifest)
		}
	}

	missing := make([]string, 0)
	for code := range expected {
		if !seen[code] {
			missing = append(missing, code)
		}
	}
	sort.Strings(missing)
	if len(missing) != 0 {
		t.Errorf("%s missing manifests: %v", kind, missing)
	}
}

func desktopManifestDetectionMode(manifest desktoplogin.PlatformManifest) string {
	switch {
	case len(manifest.AuthCookieGroups) != 0:
		return "cookie_groups"
	case len(manifest.AuthCookieNames) != 0:
		return "cookie_any"
	case len(manifest.LoginRule) != 0:
		return "login_rule"
	default:
		return ""
	}
}

func assertDesktopManifestURLs(t *testing.T, manifest desktoplogin.PlatformManifest) {
	t.Helper()
	allowed := make(map[string]bool, len(manifest.AllowedOrigins))
	for _, raw := range manifest.AllowedOrigins {
		parsed, err := url.Parse(raw)
		if err != nil || parsed.Scheme != "https" || parsed.Host == "" || parsed.Path != "" || parsed.RawQuery != "" || parsed.Fragment != "" {
			t.Errorf("%s has unsafe allowed origin %q", manifest.PlatformCode, raw)
			continue
		}
		allowed[parsed.Scheme+"://"+parsed.Host] = true
	}
	for field, raw := range map[string]string{"login_url": manifest.LoginURL, "home_url": manifest.HomeURL} {
		parsed, err := url.Parse(raw)
		if err != nil || parsed.Scheme != "https" || parsed.Host == "" || parsed.User != nil {
			t.Errorf("%s has unsafe %s %q", manifest.PlatformCode, field, raw)
			continue
		}
		if !allowed[parsed.Scheme+"://"+parsed.Host] {
			t.Errorf("%s %s origin is not allowlisted: %q", manifest.PlatformCode, field, raw)
		}
	}
}

func assertReadOnlyDesktopLoginRule(t *testing.T, manifest desktoplogin.PlatformManifest) {
	t.Helper()
	var payload map[string]json.RawMessage
	if err := json.Unmarshal(manifest.LoginRule, &payload); err != nil {
		t.Errorf("%s login rule is invalid JSON: %v", manifest.PlatformCode, err)
		return
	}
	allowed := map[string]bool{
		"platform_code": true, "platform_name": true, "home_url": true, "login_url": true,
		"logged_in_selectors": true, "logged_in_check_js": true,
		"login_composer_selectors": true,
		"login_prepare_steps":      true, "login_check": true,
	}
	for key := range payload {
		if !allowed[key] {
			t.Errorf("%s desktop login rule leaks field %q", manifest.PlatformCode, key)
		}
	}
	if len(payload["login_check"]) == 0 && len(payload["logged_in_selectors"]) == 0 && len(payload["logged_in_check_js"]) == 0 {
		t.Errorf("%s desktop login rule has no detector", manifest.PlatformCode)
	}
}
