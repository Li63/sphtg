package selfmedia

import (
	"strings"
	"testing"

	"github.com/yuanxujie/geo-system/internal/domain/platform"
	"github.com/yuanxujie/geo-system/internal/domain/platformaccount"
)

func TestSohuLoginSubjectRequiresBoundTarget(t *testing.T) {
	bound := platform.CookieBundle{Extra: map[string]string{"sohu_target_account_name": "Test Matrix"}}
	hash, err := loginSubjectHash("sohu", bound, "12345")
	if err != nil || hash != platformaccount.HashPlatformSubject("sohu", "12345") {
		t.Fatalf("valid subject did not bind: hash=%q err=%v", hash, err)
	}
	for _, tc := range []struct {
		name    string
		bundle  platform.CookieBundle
		subject string
	}{
		{"missing target", platform.CookieBundle{}, "12345"},
		{"target without subject", bound, ""},
		{"zero subject", bound, "0"},
		{"leading zero", bound, "012345"},
		{"nondecimal", bound, "matrix-name"},
		{"invalid target", platform.CookieBundle{Extra: map[string]string{"sohu_target_account_name": "line\nfeed"}}, "12345"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := loginSubjectHash("sohu", tc.bundle, tc.subject); err == nil {
				t.Fatal("unverified subject accepted")
			}
		})
	}
	if hash, err := loginSubjectHash("sohu", platform.CookieBundle{}, ""); err != nil || hash != "" {
		t.Fatalf("legacy unbound account should remain unbound: %q %v", hash, err)
	}
	if hash, err := loginSubjectHash("zhihu", bound, "opaque"); err != nil || hash != "" {
		t.Fatalf("other platform changed: %q %v", hash, err)
	}
}

func TestBaijiahaoLoginSubjectRequiresCanonicalComposite(t *testing.T) {
	valid := strings.Repeat("a", 32) + "." + strings.Repeat("b", 64)
	hash, err := loginSubjectHash("baijiahao", platform.CookieBundle{}, valid)
	if err != nil || hash != platformaccount.HashPlatformSubject("baijiahao", valid) {
		t.Fatalf("valid Baijiahao subject did not bind: hash=%q err=%v", hash, err)
	}
	other := strings.Repeat("a", 32) + "." + strings.Repeat("c", 64)
	otherHash, err := loginSubjectHash("baijiahao", platform.CookieBundle{}, other)
	if err != nil || otherHash == hash {
		t.Fatal("different platform author would reuse the same binding")
	}
	for _, subject := range []string{
		" " + valid, valid + " ", strings.ToUpper(valid),
		strings.Repeat("a", 31) + "." + strings.Repeat("b", 64),
		strings.Repeat("a", 32) + strings.Repeat("b", 64),
		strings.Repeat("g", 32) + "." + strings.Repeat("b", 64),
		strings.Repeat("a", 32) + "." + strings.Repeat("b", 63),
	} {
		if got, err := loginSubjectHash("baijiahao", platform.CookieBundle{}, subject); err == nil || got != "" {
			t.Fatalf("malformed Baijiahao subject accepted: hash=%q err=%v", got, err)
		}
	}
	if got, err := loginSubjectHash("baijiahao", platform.CookieBundle{}, ""); err != nil || got != "" {
		t.Fatalf("legacy unbound login changed: hash=%q err=%v", got, err)
	}
}

func TestPythonBaijiaLoginWaitsForVerifiedEditorSubject(t *testing.T) {
	valid := strings.Repeat("a", 32) + "." + strings.Repeat("b", 64)
	for _, candidate := range []string{"", " ", strings.Repeat("a", 32), strings.ToUpper(valid)} {
		if pythonLoginSubjectReady("baijiahao", candidate) {
			t.Fatalf("unverified Baijiahao author accepted: %q", candidate)
		}
	}
	if !pythonLoginSubjectReady("baijiahao", valid) {
		t.Fatal("verified Baijiahao author remained pending")
	}
	for _, platformCode := range []string{"toutiao", "sohu", "zhihu"} {
		if !pythonLoginSubjectReady(platformCode, "") {
			t.Fatalf("other platform login changed: %s", platformCode)
		}
	}
}

func TestBoundSubjectReloginRequiresSubjectAwareBrowser(t *testing.T) {
	for _, platformCode := range []string{"toutiao", "sohu", "baijiahao"} {
		if !subjectAwareLoginRequired(platformCode) ||
			!boundSubjectLoginNeedsPython(platformCode, "existing-hash", false) {
			t.Fatalf("bound %s account would enter a browser path that cannot collect its subject", platformCode)
		}
		if boundSubjectLoginNeedsPython(platformCode, "", false) ||
			boundSubjectLoginNeedsPython(platformCode, "existing-hash", true) {
			t.Fatalf("unbound or Python-capable %s login changed", platformCode)
		}
	}
	if subjectAwareLoginRequired("zhihu") ||
		boundSubjectLoginNeedsPython("zhihu", "existing-hash", false) {
		t.Fatal("other platform login changed")
	}
}

func TestToutiaoLoginSubjectRequiresNumericCreatorID(t *testing.T) {
	valid := "1234567890123456"
	hash, err := loginSubjectHash("toutiao", platform.CookieBundle{}, valid)
	if err != nil || hash != platformaccount.HashPlatformSubject("toutiao", valid) {
		t.Fatalf("valid Toutiao subject did not bind: hash=%q err=%v", hash, err)
	}
	for _, subject := range []string{"0", "0123", "-123", "123/", strings.Repeat("1", 33), " 123"} {
		if got, err := loginSubjectHash("toutiao", platform.CookieBundle{}, subject); err == nil || got != "" {
			t.Fatalf("malformed Toutiao subject accepted: hash=%q err=%v", got, err)
		}
	}
	if got, err := loginSubjectHash("toutiao", platform.CookieBundle{}, ""); err != nil || got != "" {
		t.Fatalf("legacy unbound login changed: hash=%q err=%v", got, err)
	}
}
