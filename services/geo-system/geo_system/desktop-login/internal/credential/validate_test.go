package credential

import (
	"strings"
	"testing"

	"github.com/yuanxujie/geo-system/desktop-login/internal/api"
)

func validBundle() api.BundleV2 {
	return api.BundleV2{
		SchemaVersion: 2,
		PrimaryOrigin: "https://app.example.com",
		Cookies:       []api.CookieV2{{Name: "session", Value: "secret", Domain: ".example.com", Path: "/"}},
		Origins: []api.OriginStorage{{
			Origin: "https://app.example.com", LocalStorage: map[string]string{"token": "value"},
		}},
	}
}

func TestNormalizeEnforcesServerLimits(t *testing.T) {
	bundle := validBundle()
	bundle.Cookies = make([]api.CookieV2, 501)
	for index := range bundle.Cookies {
		bundle.Cookies[index] = api.CookieV2{Name: "session", Value: "x", Domain: "example.com", Path: "/"}
	}
	if _, err := NormalizeAndValidate(bundle, manifest()); err == nil {
		t.Fatal("more than 500 cookies accepted")
	}

	bundle = validBundle()
	bundle.Origins[0].LocalStorage = map[string]string{"large": strings.Repeat("x", maxStorageBytes+1)}
	if _, err := NormalizeAndValidate(bundle, manifest()); err == nil {
		t.Fatal("more than 1 MiB unique storage accepted")
	}

	bundle = validBundle()
	bundle.Extra = map[string]string{"large": strings.Repeat("x", (2<<20)+1)}
	if _, err := NormalizeAndValidate(bundle, manifest()); err == nil {
		t.Fatal("more than 2 MiB bundle accepted")
	}
}

func TestNormalizeDoesNotDoubleCountPrimaryStorageMirror(t *testing.T) {
	bundle := validBundle()
	bundle.Origins[0].LocalStorage = map[string]string{"large": strings.Repeat("x", 600<<10)}

	got, err := NormalizeAndValidate(bundle, manifest())
	if err != nil {
		t.Fatalf("valid mirrored storage was double-counted: %v", err)
	}
	if len(got.LocalStorage["large"]) != 600<<10 {
		t.Fatal("primary storage compatibility mirror was not preserved")
	}
}

func TestNormalizeEnforcesStorageLimitWithoutOrigins(t *testing.T) {
	bundle := validBundle()
	bundle.Origins = nil
	bundle.LocalStorage = map[string]string{"large": strings.Repeat("x", maxStorageBytes+1)}

	if _, err := NormalizeAndValidate(bundle, manifest()); err == nil {
		t.Fatal("oversized flat storage accepted")
	}
}

func manifest() api.PlatformManifest {
	return api.PlatformManifest{
		PlatformCode: "example", BundleSchemaVersion: 2, RuleVersion: "7",
		AllowedOrigins: []string{"https://app.example.com", "https://passport.example.com"},
	}
}

func TestNormalizeMirrorsPrimaryStorage(t *testing.T) {
	bundle, err := NormalizeAndValidate(validBundle(), manifest())
	if err != nil {
		t.Fatal(err)
	}
	if bundle.Domain != "app.example.com" || bundle.Cookies[0].Domain != ".example.com" {
		t.Fatalf("unexpected domains: %+v", bundle)
	}
	if bundle.LocalStorage["token"] != "value" || bundle.RuleVersion != "7" {
		t.Fatalf("compatibility fields not normalized: %+v", bundle)
	}
}

func TestNormalizeRejectsForeignData(t *testing.T) {
	bundle := validBundle()
	bundle.Cookies[0].Domain = "evil.example.net"
	if _, err := NormalizeAndValidate(bundle, manifest()); err == nil {
		t.Fatal("foreign cookie domain accepted")
	}
	bundle = validBundle()
	bundle.Origins[0].Origin = "https://evil.example.net"
	if _, err := NormalizeAndValidate(bundle, manifest()); err == nil {
		t.Fatal("foreign storage origin accepted")
	}
}

func TestNormalizeAllowsEmptyCookieValueAndAllowedSubdomain(t *testing.T) {
	bundle := validBundle()
	bundle.Cookies[0] = api.CookieV2{Name: "marker", Value: "", Domain: "child.app.example.com", Path: "/"}
	if _, err := NormalizeAndValidate(bundle, manifest()); err != nil {
		t.Fatalf("server-compatible cookie rejected: %v", err)
	}
}

func TestNormalizeAllowsStorageOnlyAIState(t *testing.T) {
	bundle := validBundle()
	bundle.Cookies = nil

	got, err := NormalizeAndValidate(bundle, manifest())
	if err != nil {
		t.Fatalf("storage-only credential rejected: %v", err)
	}
	if got.LocalStorage["token"] != "value" {
		t.Fatalf("primary storage was not preserved: %+v", got)
	}
}

func TestNormalizeRejectsEmptyCredentialState(t *testing.T) {
	bundle := validBundle()
	bundle.Cookies = nil
	bundle.Origins[0].LocalStorage = nil

	if _, err := NormalizeAndValidate(bundle, manifest()); err == nil {
		t.Fatal("empty credential state accepted")
	}
}
