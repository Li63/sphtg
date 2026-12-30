package desktoplogin

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"strings"
	"time"

	"golang.org/x/net/publicsuffix"
)

const (
	BundleSchemaVersion = 2
	MaxBundleBytes      = 2 << 20
	MaxCookies          = 500
	MaxStorageBytes     = 1 << 20
)

var (
	ErrBundleTooLarge       = errors.New("desktop login: bundle exceeds 2 MiB")
	ErrTooManyCookies       = errors.New("desktop login: bundle exceeds 500 cookies")
	ErrStorageTooLarge      = errors.New("desktop login: storage exceeds 1 MiB")
	ErrInvalidBundle        = errors.New("desktop login: invalid bundle v2")
	ErrCredentialDomain     = errors.New("desktop login: credential domain is not allowed")
	ErrNoAllowedOrigins     = errors.New("desktop login: platform manifest has no allowed origins")
	ErrUnsupportedBundleVer = errors.New("desktop login: unsupported bundle schema version")
)

type BundleV2 struct {
	SchemaVersion  int               `json:"schema_version"`
	Domain         string            `json:"domain"`
	PrimaryOrigin  string            `json:"primary_origin"`
	Cookies        []CookieV2        `json:"cookies"`
	Origins        []OriginStorage   `json:"origins"`
	LocalStorage   map[string]string `json:"local_storage,omitempty"`
	SessionStorage map[string]string `json:"session_storage,omitempty"`
	Extra          map[string]string `json:"extra,omitempty"`
	CapturedAt     time.Time         `json:"captured_at"`
	BrowserVersion string            `json:"browser_version,omitempty"`
	RuleVersion    string            `json:"rule_version,omitempty"`
}

type CookieV2 struct {
	Name         string  `json:"name"`
	Value        string  `json:"value"`
	Domain       string  `json:"domain,omitempty"`
	Path         string  `json:"path,omitempty"`
	Secure       bool    `json:"secure,omitempty"`
	HTTPOnly     bool    `json:"http_only,omitempty"`
	Expires      float64 `json:"expires,omitempty"`
	SameSite     string  `json:"same_site,omitempty"`
	PartitionKey string  `json:"partition_key,omitempty"`
}

type OriginStorage struct {
	Origin         string            `json:"origin"`
	LocalStorage   map[string]string `json:"local_storage,omitempty"`
	SessionStorage map[string]string `json:"session_storage,omitempty"`
}

func ValidateBundleJSON(raw []byte, allowedOrigins []string) (*BundleV2, []byte, error) {
	if len(raw) == 0 || len(raw) > MaxBundleBytes {
		if len(raw) > MaxBundleBytes {
			return nil, nil, ErrBundleTooLarge
		}
		return nil, nil, ErrInvalidBundle
	}
	var bundle BundleV2
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&bundle); err != nil {
		return nil, nil, fmt.Errorf("%w: %v", ErrInvalidBundle, err)
	}
	if err := ensureJSONEOF(decoder); err != nil {
		return nil, nil, err
	}
	if bundle.SchemaVersion != BundleSchemaVersion {
		return nil, nil, ErrUnsupportedBundleVer
	}
	if len(bundle.Cookies) > MaxCookies {
		return nil, nil, ErrTooManyCookies
	}
	if !bundleHasCredentialMaterial(&bundle) {
		return nil, nil, ErrInvalidBundle
	}
	allowedHosts, allowedOriginSet := normalizeAllowedOrigins(allowedOrigins)
	if len(allowedOriginSet) == 0 {
		return nil, nil, ErrNoAllowedOrigins
	}
	bundleHost := normalizeHost(bundle.Domain)
	if bundleHost == "" || !hostAllowed(bundleHost, allowedHosts) {
		return nil, nil, ErrCredentialDomain
	}
	primaryOrigin, err := canonicalOrigin(bundle.PrimaryOrigin)
	if err != nil || !allowedOriginSet[primaryOrigin] {
		return nil, nil, ErrCredentialDomain
	}
	bundle.PrimaryOrigin = primaryOrigin
	for i := range bundle.Cookies {
		cookie := &bundle.Cookies[i]
		if strings.TrimSpace(cookie.Name) == "" || strings.ContainsAny(cookie.Name, "\r\n\x00") || strings.ContainsAny(cookie.Value, "\r\n\x00") {
			return nil, nil, ErrInvalidBundle
		}
		host := normalizeHost(cookie.Domain)
		if host == "" {
			host = bundleHost
		}
		if host == "" || !cookieDomainAllowed(host, allowedHosts) {
			return nil, nil, ErrCredentialDomain
		}
		cookie.Domain = strings.TrimSpace(cookie.Domain)
		if cookie.Path == "" {
			cookie.Path = "/"
		}
		switch strings.ToLower(strings.TrimSpace(cookie.SameSite)) {
		case "", "lax", "strict", "none":
		default:
			return nil, nil, ErrInvalidBundle
		}
	}
	// local_storage/session_storage are compatibility mirrors of the primary
	// origin in Bundle v2. When structured origins are present, counting both
	// representations would reject an otherwise valid bundle solely because
	// the same browser storage was serialized twice.
	storageBytes := 0
	if len(bundle.Origins) == 0 {
		storageBytes = mapBytes(bundle.LocalStorage) + mapBytes(bundle.SessionStorage)
	}
	seenOrigins := make(map[string]struct{}, len(bundle.Origins))
	for i := range bundle.Origins {
		storage := &bundle.Origins[i]
		origin, err := canonicalOrigin(storage.Origin)
		if err != nil {
			return nil, nil, ErrInvalidBundle
		}
		if !allowedOriginSet[origin] {
			return nil, nil, ErrCredentialDomain
		}
		if _, exists := seenOrigins[origin]; exists {
			return nil, nil, ErrInvalidBundle
		}
		seenOrigins[origin] = struct{}{}
		storage.Origin = origin
		storageBytes += len(origin) + mapBytes(storage.LocalStorage) + mapBytes(storage.SessionStorage)
		if storageBytes > MaxStorageBytes {
			return nil, nil, ErrStorageTooLarge
		}
	}
	if storageBytes > MaxStorageBytes {
		return nil, nil, ErrStorageTooLarge
	}
	canonical, err := json.Marshal(bundle)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: %v", ErrInvalidBundle, err)
	}
	if len(canonical) > MaxBundleBytes {
		return nil, nil, ErrBundleTooLarge
	}
	return &bundle, canonical, nil
}

func ensureJSONEOF(decoder *json.Decoder) error {
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		return ErrInvalidBundle
	}
	return nil
}

func canonicalOrigin(value string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(value))
	if err != nil || !u.IsAbs() || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" ||
		(u.Path != "" && u.Path != "/") {
		return "", ErrInvalidBundle
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", ErrInvalidBundle
	}
	return scheme + "://" + strings.ToLower(u.Host), nil
}

func normalizeAllowedOrigins(origins []string) ([]string, map[string]bool) {
	hosts := make([]string, 0, len(origins))
	originSet := make(map[string]bool, len(origins))
	seenHosts := make(map[string]struct{}, len(origins))
	for _, item := range origins {
		origin, err := canonicalOrigin(item)
		if err != nil {
			continue
		}
		u, _ := url.Parse(origin)
		host := strings.ToLower(u.Hostname())
		originSet[origin] = true
		if _, exists := seenHosts[host]; !exists {
			seenHosts[host] = struct{}{}
			hosts = append(hosts, host)
		}
	}
	return hosts, originSet
}

func normalizeHost(value string) string {
	value = strings.TrimSpace(strings.ToLower(value))
	if value == "" {
		return ""
	}
	if strings.Contains(value, "://") {
		u, err := url.Parse(value)
		if err != nil {
			return ""
		}
		return strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	}
	value = strings.TrimPrefix(value, ".")
	if host, _, err := net.SplitHostPort(value); err == nil {
		value = host
	}
	return strings.TrimSuffix(value, ".")
}

func hostAllowed(host string, allowed []string) bool {
	if host == "" {
		return false
	}
	for _, root := range allowed {
		if host == root || strings.HasSuffix(host, "."+root) {
			return true
		}
	}
	return false
}

// cookieDomainAllowed accepts both an allowed host's subdomains and the
// registrable parent domain used by cross-subdomain login cookies. The latter
// is constrained to the same eTLD+1, so public suffixes such as .com/.co.uk
// can never become credential allowlist entries.
func cookieDomainAllowed(cookieDomain string, allowedHosts []string) bool {
	cookieDomain = normalizeHost(cookieDomain)
	if cookieDomain == "" {
		return false
	}
	for _, allowedHost := range allowedHosts {
		if cookieDomain == allowedHost || strings.HasSuffix(cookieDomain, "."+allowedHost) {
			return true
		}
		if !strings.HasSuffix(allowedHost, "."+cookieDomain) {
			continue
		}
		cookieRoot, cookieErr := publicsuffix.EffectiveTLDPlusOne(cookieDomain)
		allowedRoot, allowedErr := publicsuffix.EffectiveTLDPlusOne(allowedHost)
		if cookieErr == nil && allowedErr == nil && cookieRoot == allowedRoot {
			return true
		}
	}
	return false
}

func mapBytes(values map[string]string) int {
	total := 0
	for key, value := range values {
		total += len(key) + len(value)
	}
	return total
}

func bundleHasCredentialMaterial(bundle *BundleV2) bool {
	if bundle == nil {
		return false
	}
	if len(bundle.Cookies) > 0 || len(bundle.LocalStorage) > 0 || len(bundle.SessionStorage) > 0 || len(bundle.Extra) > 0 {
		return true
	}
	for _, origin := range bundle.Origins {
		if len(origin.LocalStorage) > 0 || len(origin.SessionStorage) > 0 {
			return true
		}
	}
	return false
}
