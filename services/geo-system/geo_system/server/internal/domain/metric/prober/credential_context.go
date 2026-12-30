package prober

import (
	"bytes"
	"encoding/json"
	"errors"
	"net"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/yuanxujie/geo-system/internal/domain/platform"
	"github.com/yuanxujie/geo-system/internal/infra/browser"
)

// AcquireMetricCredentialContext obtains the metric-only browser context whose
// in-memory identity includes a keyed digest of the canonical credential
// bundle. Raw cookies/storage and the digest key never leave these packages.
func AcquireMetricCredentialContext(mgr *browser.Manager, accountID int64, proxyURL string, bundle platform.CookieBundle, scope string) (*browser.IsolatedContext, error) {
	if mgr == nil {
		return nil, errors.New("metric browser manager is nil")
	}
	material, err := canonicalMetricCredentialMaterial(bundle)
	if err != nil {
		return nil, err
	}
	return mgr.MetricIsolatedContextForWithProxy(accountID, proxyURL, material, scope)
}

// DiscardMetricCredentialContext removes one credential/scope variant without
// exposing its digest or disrupting a parallel manual-browser scope.
func DiscardMetricCredentialContext(mgr *browser.Manager, accountID int64, proxyURL string, bundle platform.CookieBundle, scope string) error {
	if mgr == nil {
		return nil
	}
	material, err := canonicalMetricCredentialMaterial(bundle)
	if err != nil {
		return err
	}
	return mgr.DiscardMetricContext(accountID, proxyURL, material, scope)
}

// canonicalMetricCredentialMaterial removes capture-only metadata and orders
// set-like slices. Thus re-reading the same credentials reuses a context even
// when cookie/origin ordering or capture timestamps differ, while any actual
// cookie/storage/token change produces different HMAC input.
func canonicalMetricCredentialMaterial(bundle platform.CookieBundle) ([]byte, error) {
	canonical := bundle
	canonical.CapturedAt = time.Time{}
	canonical.BrowserVersion = ""
	canonical.RuleVersion = ""
	canonical.Domain = strings.ToLower(strings.TrimSpace(canonical.Domain))
	if !canonical.ExpiresAt.IsZero() {
		canonical.ExpiresAt = canonical.ExpiresAt.UTC()
	}
	canonical.PrimaryOrigin = canonicalCredentialOrigin(canonical.PrimaryOrigin)
	canonical.Cookies = append([]platform.Cookie(nil), bundle.Cookies...)
	for i := range canonical.Cookies {
		canonical.Cookies[i].Domain = strings.ToLower(strings.TrimSpace(canonical.Cookies[i].Domain))
	}
	sort.Slice(canonical.Cookies, func(i, j int) bool {
		left, _ := json.Marshal(canonical.Cookies[i])
		right, _ := json.Marshal(canonical.Cookies[j])
		return bytes.Compare(left, right) < 0
	})
	canonical.Origins = append([]platform.StorageOrigin(nil), bundle.Origins...)
	for i := range canonical.Origins {
		canonical.Origins[i].Origin = canonicalCredentialOrigin(canonical.Origins[i].Origin)
	}
	sort.Slice(canonical.Origins, func(i, j int) bool {
		left, _ := json.Marshal(canonical.Origins[i])
		right, _ := json.Marshal(canonical.Origins[j])
		return bytes.Compare(left, right) < 0
	})
	return json.Marshal(canonical)
}

func canonicalCredentialOrigin(raw string) string {
	raw = strings.TrimSpace(raw)
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return strings.TrimRight(raw, "/")
	}
	scheme := strings.ToLower(u.Scheme)
	hostname := strings.ToLower(u.Hostname())
	port := u.Port()
	if (scheme == "http" && port == "80") || (scheme == "https" && port == "443") {
		port = ""
	}
	host := hostname
	if port != "" {
		host = net.JoinHostPort(hostname, port)
	} else if strings.Contains(hostname, ":") {
		host = "[" + hostname + "]"
	}
	return scheme + "://" + host
}
