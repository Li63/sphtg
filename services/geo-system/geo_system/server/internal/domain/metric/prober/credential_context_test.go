package prober

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/yuanxujie/geo-system/internal/domain/metric/rule"
	"github.com/yuanxujie/geo-system/internal/domain/platform"
	"github.com/yuanxujie/geo-system/internal/infra/browser"
)

func TestCanonicalMetricCredentialMaterialIgnoresCaptureMetadataAndOrdering(t *testing.T) {
	a := platform.CookieBundle{
		Domain: ".EXAMPLE.COM", CapturedAt: time.Unix(1, 0), BrowserVersion: "old", RuleVersion: "r1",
		Cookies: []platform.Cookie{
			{Name: "b", Value: "2", Domain: ".example.com", Path: "/"},
			{Name: "a", Value: "1", Domain: ".example.com", Path: "/"},
		},
		Origins: []platform.StorageOrigin{
			{Origin: "HTTPS://B.EXAMPLE.COM:443/path", LocalStorage: map[string]string{"b": "2"}},
			{Origin: "https://a.example.com", LocalStorage: map[string]string{"a": "1"}},
		},
	}
	b := a
	b.Domain = ".example.com"
	b.CapturedAt = time.Unix(9, 0)
	b.BrowserVersion = "new"
	b.RuleVersion = "r2"
	b.Cookies = []platform.Cookie{a.Cookies[1], a.Cookies[0]}
	b.Origins = []platform.StorageOrigin{a.Origins[1], a.Origins[0]}

	ma, err := canonicalMetricCredentialMaterial(a)
	if err != nil {
		t.Fatal(err)
	}
	mb, err := canonicalMetricCredentialMaterial(b)
	if err != nil {
		t.Fatal(err)
	}
	if string(ma) != string(mb) {
		t.Fatalf("same credentials produced different canonical material:\n%s\n%s", ma, mb)
	}
	b.Cookies[0].Value = "changed"
	changed, err := canonicalMetricCredentialMaterial(b)
	if err != nil {
		t.Fatal(err)
	}
	if string(ma) == string(changed) {
		t.Fatal("credential value change did not alter canonical material")
	}
}

func TestMetricCredentialContextReusesSameBundleAndIsolatesChangedBundle(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`<!doctype html><html><body>credential context</body></html>`))
	}))
	defer srv.Close()
	mgr := browser.New(browser.Options{Headless: true, ChromiumPath: testBrowserBinary(t)})
	defer func() { _ = mgr.Close() }()
	const accountID int64 = 93001
	bundle := platform.CookieBundle{LocalStorage: map[string]string{"credential": "v1"}}

	first, err := AcquireMetricCredentialContext(mgr, accountID, "", bundle, "")
	if err != nil {
		t.Fatal(err)
	}
	page, err := first.NewPage()
	if err != nil {
		t.Fatal(err)
	}
	if err := page.Navigate(srv.URL); err != nil {
		t.Fatal(err)
	}
	_ = page.WaitLoad()
	page.MustEval(`() => localStorage.setItem('context-marker', 'same-credential')`)
	_ = page.Close()

	same := bundle
	same.CapturedAt = time.Now()
	reused, err := AcquireMetricCredentialContext(mgr, accountID, "", same, "")
	if err != nil {
		t.Fatal(err)
	}
	page, err = reused.NewPage()
	if err != nil {
		t.Fatal(err)
	}
	if err := page.Navigate(srv.URL); err != nil {
		t.Fatal(err)
	}
	_ = page.WaitLoad()
	if got := page.MustEval(`() => localStorage.getItem('context-marker') || ''`).Str(); got != "same-credential" {
		t.Fatalf("same credential did not reuse context state: %q", got)
	}
	_ = page.Close()

	changed := bundle
	changed.LocalStorage = map[string]string{"credential": "v2"}
	isolated, err := AcquireMetricCredentialContext(mgr, accountID, "", changed, "")
	if err != nil {
		t.Fatal(err)
	}
	page, err = isolated.NewPage()
	if err != nil {
		t.Fatal(err)
	}
	if err := page.Navigate(srv.URL); err != nil {
		t.Fatal(err)
	}
	_ = page.WaitLoad()
	if got := page.MustEval(`() => localStorage.getItem('context-marker') || ''`).Str(); got != "" {
		t.Fatalf("changed credential inherited old context state: %q", got)
	}
	_ = page.Close()
	_ = mgr.DiscardAllAccountContexts(accountID)
}

func TestManualCandidateHealthCannotReuseInteractiveCredentialScope(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`<!doctype html><html><body><script>
if (localStorage.getItem('interactive-auth') === 'yes') {
  document.body.innerHTML = '<textarea id="composer"></textarea>';
} else {
  document.body.innerHTML = '<button id="login">登录</button>';
}
</script></body></html>`))
	}))
	defer srv.Close()
	mgr := browser.New(browser.Options{Headless: true, ChromiumPath: testBrowserBinary(t)})
	defer func() { _ = mgr.Close() }()
	const accountID int64 = 93002
	bundle := platform.CookieBundle{}

	interactiveScope := "manual-session:17"
	interactive, err := AcquireMetricCredentialContext(mgr, accountID, "", bundle, interactiveScope)
	if err != nil {
		t.Fatal(err)
	}
	page, err := interactive.NewPage()
	if err != nil {
		t.Fatal(err)
	}
	if err := page.Navigate(srv.URL); err != nil {
		t.Fatal(err)
	}
	_ = page.WaitLoad()
	page.MustEval(`() => localStorage.setItem('interactive-auth', 'yes')`)
	_ = page.Close()

	hc := rule.HealthCheck{URL: srv.URL, AllOf: []rule.LoginCheckRule{
		{Kind: "no_text", Texts: []string{"登录"}},
		{Kind: "has_visible", Selectors: []string{"#composer"}},
	}}
	p := NewRuleProber(&rule.Rule{PlatformCode: "candidate-scope", HomeURL: srv.URL, HealthCheck: rawJSON(t, hc)})
	candidateScope := "manual-candidate:17"
	report, err := p.CheckHealthInCredentialScope(context.Background(), mgr, &platform.Account{ID: accountID, Cookies: bundle}, "", candidateScope)
	if err != nil {
		t.Fatal(err)
	}
	if report.OK || report.Status != "expired" {
		t.Fatalf("candidate validation passed using interactive context state: %+v", report)
	}
	_ = DiscardMetricCredentialContext(mgr, accountID, "", bundle, candidateScope)
	_ = DiscardMetricCredentialContext(mgr, accountID, "", bundle, interactiveScope)
}

func TestRestoreStorageDoesNotInjectV2PrimaryMirrorIntoDifferentOrigin(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`<!doctype html><html><body>chat</body></html>`))
	}))
	defer srv.Close()
	mgr := browser.New(browser.Options{Headless: true, ChromiumPath: testBrowserBinary(t)})
	defer func() { _ = mgr.Close() }()
	const accountID int64 = 93003
	bundle := platform.CookieBundle{
		SchemaVersion: 2,
		PrimaryOrigin: "https://auth.example.invalid",
		LocalStorage:  map[string]string{"access_token": "must-not-cross-origin"},
	}
	ictx, err := AcquireMetricCredentialContext(mgr, accountID, "", bundle, "")
	if err != nil {
		t.Fatal(err)
	}
	page, err := ictx.NewPage()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = page.Close(); _ = mgr.DiscardAllAccountContexts(accountID) }()
	if err := page.Navigate(srv.URL); err != nil {
		t.Fatal(err)
	}
	_ = page.WaitLoad()
	restored, err := restoreStorageAndNavigateTarget(page, srv.URL, bundle)
	if err != nil {
		t.Fatal(err)
	}
	if restored {
		t.Fatal("mismatched PrimaryOrigin root mirror was treated as target storage")
	}
	if got := page.MustEval(`() => localStorage.getItem('access_token') || ''`).Str(); got != "" {
		t.Fatalf("mismatched PrimaryOrigin storage was injected into target: %q", got)
	}
}
