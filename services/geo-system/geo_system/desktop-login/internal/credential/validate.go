package credential

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"
	"time"

	"golang.org/x/net/publicsuffix"

	"github.com/yuanxujie/geo-system/desktop-login/internal/api"
)

const (
	maxBundleBytes    = 2 << 20
	maxCookies        = 500
	maxStorageOrigins = 24
	maxStorageEntries = 5000
	maxFieldBytes     = 1 << 20
	maxStorageBytes   = 1 << 20
)

func NormalizeAndValidate(bundle api.BundleV2, manifest api.PlatformManifest) (api.BundleV2, error) {
	if bundle.SchemaVersion == 0 {
		bundle.SchemaVersion = 2
	}
	if bundle.SchemaVersion != 2 || manifest.BundleSchemaVersion != 2 {
		return api.BundleV2{}, errors.New("不支持的登录态格式版本")
	}
	if !hasCredentialMaterial(bundle) {
		return api.BundleV2{}, errors.New("登录态没有可同步凭据")
	}
	if len(bundle.Cookies) > maxCookies || len(bundle.Origins) > maxStorageOrigins {
		return api.BundleV2{}, errors.New("登录态内容超出安全限制")
	}
	allowed, err := allowedOrigins(manifest.AllowedOrigins)
	if err != nil {
		return api.BundleV2{}, err
	}
	primary, err := canonicalOrigin(bundle.PrimaryOrigin)
	if err != nil || !allowed[primary] {
		return api.BundleV2{}, errors.New("登录态主 origin 不在平台允许范围")
	}
	bundle.PrimaryOrigin = primary
	primaryURL, _ := url.Parse(primary)
	if strings.TrimSpace(bundle.Domain) == "" {
		bundle.Domain = primaryURL.Hostname()
	}
	allowedHosts := make([]string, 0, len(allowed))
	for item := range allowed {
		u, _ := url.Parse(item)
		allowedHosts = append(allowedHosts, strings.ToLower(u.Hostname()))
	}
	bundle.Domain = normalizeHost(bundle.Domain)
	if !bundleHostAllowed(bundle.Domain, allowedHosts) {
		return api.BundleV2{}, errors.New("登录态 domain 不在平台允许范围")
	}
	for index := range bundle.Cookies {
		cookie := &bundle.Cookies[index]
		cookie.Name = strings.TrimSpace(cookie.Name)
		// A leading dot is credential data, not cosmetic formatting: Chromium uses
		// it to distinguish a parent-domain cookie (sent to subdomains) from a
		// host-only cookie. Validate a normalized copy but preserve that semantic
		// marker in the bundle uploaded to the cloud.
		cookie.Domain = strings.TrimRight(strings.ToLower(strings.TrimSpace(cookie.Domain)), ".")
		validationDomain := strings.TrimPrefix(cookie.Domain, ".")
		if cookie.Name == "" || validationDomain == "" || strings.HasPrefix(validationDomain, ".") || strings.ContainsAny(cookie.Name, "\r\n\x00") || strings.ContainsAny(cookie.Value, "\r\n\x00") {
			return api.BundleV2{}, errors.New("登录态包含空 Cookie 字段")
		}
		if !cookieDomainAllowed(validationDomain, allowedHosts) {
			return api.BundleV2{}, fmt.Errorf("Cookie domain 不在平台允许范围: %s", cookie.Domain)
		}
		if cookie.Path == "" {
			cookie.Path = "/"
		}
		if len(cookie.Name)+len(cookie.Value)+len(cookie.Domain)+len(cookie.PartitionKey) > maxFieldBytes {
			return api.BundleV2{}, errors.New("Cookie 字段过大")
		}
		switch strings.ToLower(strings.TrimSpace(cookie.SameSite)) {
		case "", "lax", "strict", "none":
		default:
			return api.BundleV2{}, errors.New("Cookie same_site 无效")
		}
		if cookie.PartitionKey != "" {
			partitionOrigin, err := canonicalOrigin(cookie.PartitionKey)
			if err != nil || !allowed[partitionOrigin] {
				return api.BundleV2{}, errors.New("Cookie partition_key 不在平台允许范围")
			}
			cookie.PartitionKey = partitionOrigin
		}
	}
	seenOrigins := make(map[string]struct{}, len(bundle.Origins))
	storageEntries := 0
	for index := range bundle.Origins {
		item := &bundle.Origins[index]
		canonical, err := canonicalOrigin(item.Origin)
		if err != nil || !allowed[canonical] {
			return api.BundleV2{}, fmt.Errorf("storage origin 不在平台允许范围: %s", item.Origin)
		}
		if _, exists := seenOrigins[canonical]; exists {
			return api.BundleV2{}, fmt.Errorf("storage origin 重复: %s", canonical)
		}
		seenOrigins[canonical] = struct{}{}
		item.Origin = canonical
		storageEntries += len(item.LocalStorage) + len(item.SessionStorage)
		if canonical == primary {
			bundle.LocalStorage = cloneMap(item.LocalStorage)
			bundle.SessionStorage = cloneMap(item.SessionStorage)
		}
	}
	// local_storage/session_storage are compatibility mirrors of the primary
	// entry in origins. Counting both representations rejects valid bundles as
	// if their storage were twice its actual size. Only use the flat fields for
	// older bundles that do not contain origin-scoped storage.
	if len(bundle.Origins) == 0 {
		storageEntries = len(bundle.LocalStorage) + len(bundle.SessionStorage)
	}
	if storageEntries > maxStorageEntries {
		return api.BundleV2{}, errors.New("storage 条目过多")
	}
	storageBytes := 0
	if len(bundle.Origins) == 0 {
		storageBytes = mapBytes(bundle.LocalStorage) + mapBytes(bundle.SessionStorage)
	} else {
		for _, item := range bundle.Origins {
			storageBytes += len(item.Origin) + mapBytes(item.LocalStorage) + mapBytes(item.SessionStorage)
		}
	}
	if storageBytes > maxStorageBytes {
		return api.BundleV2{}, errors.New("登录态 storage 总大小超过 1 MiB")
	}
	if bundle.CapturedAt.IsZero() {
		bundle.CapturedAt = time.Now().UTC()
	}
	bundle.RuleVersion = manifest.RuleVersion
	encoded, err := json.Marshal(bundle)
	if err != nil {
		return api.BundleV2{}, err
	}
	if len(encoded) > maxBundleBytes {
		return api.BundleV2{}, errors.New("登录态总大小超过 2 MiB")
	}
	return bundle, nil
}

func allowedOrigins(items []string) (map[string]bool, error) {
	if len(items) == 0 {
		return nil, errors.New("平台未提供 allowed_origins")
	}
	out := make(map[string]bool, len(items))
	for _, item := range items {
		canonical, err := canonicalOrigin(item)
		if err != nil {
			return nil, fmt.Errorf("平台 allowed_origin 无效: %w", err)
		}
		out[canonical] = true
	}
	return out, nil
}

func canonicalOrigin(raw string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || !u.IsAbs() || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return "", errors.New("origin 格式错误")
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "https" && scheme != "http" {
		return "", errors.New("origin 协议错误")
	}
	return scheme + "://" + strings.ToLower(u.Host), nil
}

func normalizeHost(value string) string {
	value = strings.TrimSpace(strings.ToLower(value))
	if strings.Contains(value, "://") {
		parsed, err := url.Parse(value)
		if err != nil {
			return ""
		}
		return strings.TrimSuffix(strings.ToLower(parsed.Hostname()), ".")
	}
	value = strings.TrimPrefix(value, ".")
	if host, _, err := net.SplitHostPort(value); err == nil {
		value = host
	}
	return strings.TrimSuffix(value, ".")
}

func bundleHostAllowed(host string, allowedHosts []string) bool {
	for _, allowed := range allowedHosts {
		if host == allowed || strings.HasSuffix(host, "."+allowed) {
			return true
		}
	}
	return false
}

func cookieDomainAllowed(cookieDomain string, allowedHosts []string) bool {
	cookieDomain = normalizeHost(cookieDomain)
	if suffix, _ := publicsuffix.PublicSuffix(cookieDomain); suffix == cookieDomain {
		return false
	}
	for _, allowed := range allowedHosts {
		if cookieDomain == allowed || strings.HasSuffix(cookieDomain, "."+allowed) {
			return true
		}
		if !strings.HasSuffix(allowed, "."+cookieDomain) {
			continue
		}
		cookieRoot, cookieErr := publicsuffix.EffectiveTLDPlusOne(cookieDomain)
		allowedRoot, allowedErr := publicsuffix.EffectiveTLDPlusOne(allowed)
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

func cloneMap(input map[string]string) map[string]string {
	if input == nil {
		return nil
	}
	out := make(map[string]string, len(input))
	for key, value := range input {
		out[key] = value
	}
	return out
}

func hasCredentialMaterial(bundle api.BundleV2) bool {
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
