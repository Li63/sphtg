package metric

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/go-rod/rod/lib/launcher"

	"github.com/yuanxujie/geo-system/internal/domain/metric/prober"
	"github.com/yuanxujie/geo-system/internal/domain/platform"
	infraBrowser "github.com/yuanxujie/geo-system/internal/infra/browser"
)

func metricTestBrowserManager(t *testing.T) *infraBrowser.Manager {
	t.Helper()
	bin := ""
	for _, candidate := range []string{
		`C:\Program Files\Google\Chrome\Application\chrome.exe`,
		`C:\Program Files (x86)\Microsoft\Edge\Application\msedge.exe`,
		`C:\Program Files\Microsoft\Edge\Application\msedge.exe`,
	} {
		if _, err := os.Stat(candidate); err == nil {
			bin = candidate
			break
		}
	}
	if bin == "" {
		if found, ok := launcher.LookPath(); ok {
			bin = found
		}
	}
	if bin == "" {
		t.Skip("Chrome/Edge not found")
	}
	return infraBrowser.New(infraBrowser.Options{Headless: true, ChromiumPath: bin})
}

func TestReloginCommitInvalidatesOldAccountContext(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`<!doctype html><html><body>context</body></html>`))
	}))
	defer srv.Close()
	mgr := metricTestBrowserManager(t)
	defer func() { _ = mgr.Close() }()
	const accountID int64 = 9917
	oldBundle := platform.CookieBundle{LocalStorage: map[string]string{"identity": "old"}}
	newBundle := platform.CookieBundle{LocalStorage: map[string]string{"identity": "new"}}

	open := func(bundle platform.CookieBundle) string {
		t.Helper()
		isolated, err := prober.AcquireMetricCredentialContext(mgr, accountID, "", bundle, "")
		if err != nil {
			t.Fatal(err)
		}
		page, err := isolated.NewPage()
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = page.Close() }()
		if err := page.Navigate(srv.URL); err != nil {
			t.Fatal(err)
		}
		_ = page.WaitLoad()
		return page.MustEval(`() => (localStorage.getItem('credential') || '') + '|' + document.cookie`).Str()
	}

	isolated, err := prober.AcquireMetricCredentialContext(mgr, accountID, "", oldBundle, "")
	if err != nil {
		t.Fatal(err)
	}
	page, err := isolated.NewPage()
	if err != nil {
		t.Fatal(err)
	}
	if err := page.Navigate(srv.URL); err != nil {
		t.Fatal(err)
	}
	_ = page.WaitLoad()
	page.MustEval(`() => { localStorage.setItem('credential', 'old'); document.cookie='credential=old; path=/'; }`)
	_ = page.Close()

	// Ordinary work with unchanged credentials reuses the existing account
	// context, so the browser state remains available.
	before := open(oldBundle)
	if !strings.Contains(before, "old|credential=old") {
		t.Fatalf("same credential did not reuse account context: %q", before)
	}
	newIdentity, err := prober.AcquireMetricCredentialContext(mgr, accountID, "", newBundle, "")
	if err != nil {
		t.Fatal(err)
	}
	newPage, err := newIdentity.NewPage()
	if err != nil {
		t.Fatal(err)
	}
	if err := newPage.Navigate(srv.URL); err != nil {
		t.Fatal(err)
	}
	_ = newPage.WaitLoad()
	newPage.MustEval(`() => localStorage.setItem('credential', 'new-variant')`)
	_ = newPage.Close()

	// saveAccountFromLogin invokes this only after the replacement credential
	// transaction commits. The next Ask/health context must be empty.
	svc := &Service{browser: mgr}
	if err := svc.discardAccountContextsAfterCredentialCommit(accountID); err != nil {
		t.Fatal(err)
	}
	after := open(oldBundle)
	if after != "|" {
		t.Fatalf("relogin reused old cookie/storage after commit: %q", after)
	}
	if afterNew := open(newBundle); afterNew != "|" {
		t.Fatalf("relogin retained another credential digest variant after commit: %q", afterNew)
	}
}

type ephemeralCandidateProber struct {
	url       string
	seenID    int64
	returnErr error
}

func (p *ephemeralCandidateProber) Code() string { return "ephemeral-test" }
func (p *ephemeralCandidateProber) Name() string { return "ephemeral-test" }
func (p *ephemeralCandidateProber) Login(context.Context, *infraBrowser.Manager, int64, string, prober.LoginCallbacks, time.Time) (prober.LoginResult, error) {
	return prober.LoginResult{}, errors.New("not implemented")
}
func (p *ephemeralCandidateProber) Ask(context.Context, *infraBrowser.Manager, prober.AskInput) (prober.AskResult, error) {
	return prober.AskResult{}, errors.New("not implemented")
}
func (p *ephemeralCandidateProber) CheckHealth(_ context.Context, mgr *infraBrowser.Manager, account *platform.Account, proxyURL string) (platform.HealthReport, error) {
	p.seenID = account.ID
	isolated, err := prober.AcquireMetricCredentialContext(mgr, account.ID, proxyURL, account.Cookies, "")
	if err != nil {
		return platform.HealthReport{}, err
	}
	page, err := isolated.NewPage()
	if err != nil {
		return platform.HealthReport{}, err
	}
	defer func() { _ = page.Close() }()
	if err := page.Navigate(p.url); err != nil {
		return platform.HealthReport{}, err
	}
	_ = page.WaitLoad()
	page.MustEval(`() => localStorage.setItem('candidate-marker', 'must-be-discarded')`)
	return platform.HealthReport{OK: p.returnErr == nil, Status: "healthy"}, p.returnErr
}

func TestDesktopCandidateContextIsDiscardedOnSuccessAndFailure(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`<!doctype html><html><body>candidate</body></html>`))
	}))
	defer srv.Close()
	mgr := metricTestBrowserManager(t)
	defer func() { _ = mgr.Close() }()
	bundle := platform.CookieBundle{LocalStorage: map[string]string{"credential": "candidate"}}

	for _, tc := range []struct {
		name string
		err  error
	}{
		{name: "success"},
		{name: "failure", err: errors.New("synthetic failure")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake := &ephemeralCandidateProber{url: srv.URL, returnErr: tc.err}
			account := &platform.Account{ID: nextDesktopCandidateContextAccountID(), Cookies: bundle}
			_, gotErr := checkDesktopCandidateInEphemeralContext(context.Background(), fake, mgr, account, "")
			if !errors.Is(gotErr, tc.err) {
				t.Fatalf("health error=%v, want %v", gotErr, tc.err)
			}
			if fake.seenID != account.ID {
				t.Fatalf("ephemeral account ID changed: got %d want %d", fake.seenID, account.ID)
			}

			isolated, err := prober.AcquireMetricCredentialContext(mgr, account.ID, "", bundle, "")
			if err != nil {
				t.Fatal(err)
			}
			page, err := isolated.NewPage()
			if err != nil {
				t.Fatal(err)
			}
			if err := page.Navigate(srv.URL); err != nil {
				t.Fatal(err)
			}
			_ = page.WaitLoad()
			if marker := page.MustEval(`() => localStorage.getItem('candidate-marker') || ''`).Str(); marker != "" {
				t.Fatalf("ephemeral candidate context leaked after %s: %q", tc.name, marker)
			}
			_ = page.Close()
			_ = mgr.DiscardAllAccountContexts(account.ID)
		})
	}
}

var _ prober.Prober = (*ephemeralCandidateProber)(nil)
