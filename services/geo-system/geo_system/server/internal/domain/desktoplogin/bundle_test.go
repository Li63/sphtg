package desktoplogin

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestBundleV2JSONMatchesDesktopValidationShape(t *testing.T) {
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
		t.Fatalf("server bundle JSON diverged from desktop digest contract:\n got %s\nwant %s", got, want)
	}
}

func validBundleJSON(t *testing.T) []byte {
	t.Helper()
	bundle := BundleV2{
		SchemaVersion: BundleSchemaVersion,
		Domain:        "example.com",
		PrimaryOrigin: "https://app.example.com",
		Cookies:       []CookieV2{{Name: "session", Value: "secret", Domain: ".example.com", HTTPOnly: true, SameSite: "Lax"}},
		Origins: []OriginStorage{
			{Origin: "https://app.example.com", LocalStorage: map[string]string{"refresh_token": "secret"}},
		},
	}
	raw, err := json.Marshal(bundle)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestValidateBundleJSON(t *testing.T) {
	bundle, canonical, err := ValidateBundleJSON(validBundleJSON(t), []string{"https://example.com", "https://app.example.com"})
	if err != nil {
		t.Fatal(err)
	}
	if bundle.SchemaVersion != 2 || len(bundle.Cookies) != 1 || len(canonical) == 0 {
		t.Fatalf("unexpected normalized bundle: %+v", bundle)
	}
	if bundle.Cookies[0].Path != "/" {
		t.Fatalf("default cookie path=%q, want /", bundle.Cookies[0].Path)
	}
}

func TestValidateBundleRejectsSuffixConfusion(t *testing.T) {
	bundle := BundleV2{SchemaVersion: 2, Domain: "evil-example.com", PrimaryOrigin: "https://example.com", Cookies: []CookieV2{{Name: "session", Value: "x", Domain: "evil-example.com"}}}
	raw, _ := json.Marshal(bundle)
	if _, _, err := ValidateBundleJSON(raw, []string{"https://example.com"}); !errors.Is(err, ErrCredentialDomain) {
		t.Fatalf("error=%v, want ErrCredentialDomain", err)
	}
}

func TestValidateBundleAllowsRegistrableCookieParent(t *testing.T) {
	bundle := BundleV2{
		SchemaVersion: BundleSchemaVersion, Domain: "baijiahao.baidu.com",
		PrimaryOrigin: "https://baijiahao.baidu.com",
		Cookies:       []CookieV2{{Name: "session", Value: "x", Domain: ".baidu.com"}},
		Origins:       []OriginStorage{{Origin: "https://baijiahao.baidu.com"}},
	}
	raw, _ := json.Marshal(bundle)
	if _, _, err := ValidateBundleJSON(raw, []string{"https://baijiahao.baidu.com"}); err != nil {
		t.Fatalf("registrable parent cookie rejected: %v", err)
	}
}

func TestValidateBundleRejectsNamelessNewCookie(t *testing.T) {
	bundle := BundleV2{
		SchemaVersion: BundleSchemaVersion, Domain: "baijiahao.baidu.com",
		PrimaryOrigin: "https://baijiahao.baidu.com",
		Cookies: []CookieV2{
			{Name: "BDUSS", Value: "valid", Domain: ".baidu.com"},
			{Name: "", Value: "legacy", Domain: "baijiahao.baidu.com"},
		},
	}
	raw, _ := json.Marshal(bundle)
	if _, _, err := ValidateBundleJSON(raw, []string{"https://baijiahao.baidu.com"}); !errors.Is(err, ErrInvalidBundle) {
		t.Fatalf("new candidate with nameless cookie error=%v, want ErrInvalidBundle", err)
	}
}

func TestValidateBundleAllowsStorageOnlyCredential(t *testing.T) {
	bundle := BundleV2{
		SchemaVersion: BundleSchemaVersion, Domain: "app.example.com",
		PrimaryOrigin: "https://app.example.com",
		Origins: []OriginStorage{{
			Origin: "https://app.example.com", LocalStorage: map[string]string{"access_token": "secret"},
		}},
	}
	raw, _ := json.Marshal(bundle)
	if _, _, err := ValidateBundleJSON(raw, []string{"https://app.example.com"}); err != nil {
		t.Fatalf("storage-only credential rejected: %v", err)
	}
}

func TestValidateBundleRejectsNewCandidateWithThirdPartyStorage(t *testing.T) {
	bundle := BundleV2{
		SchemaVersion: BundleSchemaVersion, Domain: "mp.csdn.net",
		PrimaryOrigin: "https://mp.csdn.net",
		Cookies:       []CookieV2{{Name: "UserToken", Value: "secret", Domain: ".csdn.net"}},
		Origins: []OriginStorage{
			{Origin: "https://mp.csdn.net"},
			{Origin: "https://tracker.example.net", LocalStorage: map[string]string{"tracking": "irrelevant"}},
		},
	}
	raw, err := json.Marshal(bundle)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := ValidateBundleJSON(raw, []string{"https://passport.csdn.net", "https://mp.csdn.net"}); !errors.Is(err, ErrCredentialDomain) {
		t.Fatalf("new candidate third-party storage error=%v, want ErrCredentialDomain", err)
	}
}

func TestValidateBundleRejectsEmptyCredential(t *testing.T) {
	bundle := BundleV2{
		SchemaVersion: BundleSchemaVersion, Domain: "app.example.com",
		PrimaryOrigin: "https://app.example.com", Origins: []OriginStorage{{Origin: "https://app.example.com"}},
	}
	raw, _ := json.Marshal(bundle)
	if _, _, err := ValidateBundleJSON(raw, []string{"https://app.example.com"}); !errors.Is(err, ErrInvalidBundle) {
		t.Fatalf("empty credential error=%v, want ErrInvalidBundle", err)
	}
}

func TestValidateBundleRejectsPublicSuffixCookie(t *testing.T) {
	bundle := BundleV2{
		SchemaVersion: BundleSchemaVersion, Domain: "baijiahao.baidu.com",
		PrimaryOrigin: "https://baijiahao.baidu.com",
		Cookies:       []CookieV2{{Name: "session", Value: "x", Domain: ".com"}},
		Origins:       []OriginStorage{{Origin: "https://baijiahao.baidu.com"}},
	}
	raw, _ := json.Marshal(bundle)
	if _, _, err := ValidateBundleJSON(raw, []string{"https://baijiahao.baidu.com"}); !errors.Is(err, ErrCredentialDomain) {
		t.Fatalf("public suffix error=%v, want ErrCredentialDomain", err)
	}
}

func TestValidateBundleLimits(t *testing.T) {
	cookies := make([]CookieV2, MaxCookies+1)
	for i := range cookies {
		cookies[i] = CookieV2{Name: "c", Value: "v", Domain: "example.com"}
	}
	raw, _ := json.Marshal(BundleV2{SchemaVersion: 2, Domain: "example.com", PrimaryOrigin: "https://example.com", Cookies: cookies})
	if _, _, err := ValidateBundleJSON(raw, []string{"https://example.com"}); !errors.Is(err, ErrTooManyCookies) {
		t.Fatalf("cookie limit error=%v", err)
	}

	raw, _ = json.Marshal(BundleV2{
		SchemaVersion: 2, Domain: "example.com", PrimaryOrigin: "https://example.com", Cookies: []CookieV2{{Name: "c", Value: "v", Domain: "example.com"}},
		LocalStorage: map[string]string{"large": strings.Repeat("x", MaxStorageBytes+1)},
	})
	if _, _, err := ValidateBundleJSON(raw, []string{"https://example.com"}); !errors.Is(err, ErrStorageTooLarge) {
		t.Fatalf("storage limit error=%v", err)
	}
}

func TestValidateBundleDoesNotDoubleCountPrimaryOriginStorageMirror(t *testing.T) {
	storageValue := strings.Repeat("x", 600<<10)
	storage := map[string]string{"access_token": storageValue}
	bundle := BundleV2{
		SchemaVersion:  BundleSchemaVersion,
		Domain:         "app.example.com",
		PrimaryOrigin:  "https://app.example.com",
		LocalStorage:   storage,
		SessionStorage: map[string]string{},
		Origins: []OriginStorage{{
			Origin:         "https://app.example.com",
			LocalStorage:   storage,
			SessionStorage: map[string]string{},
		}},
	}
	raw, err := json.Marshal(bundle)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := ValidateBundleJSON(raw, []string{"https://app.example.com"}); err != nil {
		t.Fatalf("mirrored primary-origin storage rejected: %v", err)
	}
}

func TestValidateBundleRejectsUniqueOriginStorageOverLimit(t *testing.T) {
	bundle := BundleV2{
		SchemaVersion: BundleSchemaVersion,
		Domain:        "app.example.com",
		PrimaryOrigin: "https://app.example.com",
		Origins: []OriginStorage{{
			Origin:       "https://app.example.com",
			LocalStorage: map[string]string{"access_token": strings.Repeat("x", MaxStorageBytes)},
		}},
	}
	raw, err := json.Marshal(bundle)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := ValidateBundleJSON(raw, []string{"https://app.example.com"}); !errors.Is(err, ErrStorageTooLarge) {
		t.Fatalf("unique storage limit error=%v, want ErrStorageTooLarge", err)
	}
}

func TestValidateBundleRejectsCamelCaseContract(t *testing.T) {
	raw := []byte(`{"schemaVersion":2,"domain":"example.com","primary_origin":"https://example.com","cookies":[],"origins":[]}`)
	if _, _, err := ValidateBundleJSON(raw, []string{"https://example.com"}); !errors.Is(err, ErrInvalidBundle) {
		t.Fatalf("camelCase error=%v, want ErrInvalidBundle", err)
	}
}

func TestBundleUsesSnakeCase(t *testing.T) {
	raw := string(validBundleJSON(t))
	for _, key := range []string{`"http_only"`, `"same_site"`, `"local_storage"`} {
		if !strings.Contains(raw, key) {
			t.Fatalf("bundle JSON missing snake_case key %s: %s", key, raw)
		}
	}
	if strings.Contains(raw, "httpOnly") || strings.Contains(raw, "localStorage") {
		t.Fatalf("camelCase leaked into upload schema: %s", raw)
	}
}
