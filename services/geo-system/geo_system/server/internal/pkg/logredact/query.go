// Package logredact removes reusable credentials from values that cross a
// logging boundary.
package logredact

import (
	"net/url"
	"regexp"
	"strings"
)

const redactedValue = "REDACTED"

var urlInTextRE = regexp.MustCompile(`https?://[^\s"'<>]+`)

var sensitiveQueryParts = map[string]struct{}{
	"auth":          {},
	"authorization": {},
	"cookie":        {},
	"credential":    {},
	"credentials":   {},
	"key":           {},
	"passwd":        {},
	"password":      {},
	"secret":        {},
	"sign":          {},
	"signature":     {},
	"token":         {},
}

// IsSensitiveQueryKey reports whether a query key names a reusable secret.
// Separators and camel-case spellings are both accepted: access_token,
// api-key, apiKey, authToken, and similar compound names are all protected.
func IsSensitiveQueryKey(key string) bool {
	trimmed := strings.TrimSpace(key)
	if trimmed == "" {
		return false
	}
	lower := strings.ToLower(trimmed)
	parts := strings.FieldsFunc(lower, func(r rune) bool {
		return r == '_' || r == '-' || r == '.' || r == '[' || r == ']'
	})
	for _, part := range parts {
		if _, ok := sensitiveQueryParts[part]; ok {
			return true
		}
	}

	// Query keys frequently use camelCase. Removing separators also covers the
	// common compact spellings without treating unrelated words such as
	// "monkey" as a key credential.
	compact := strings.NewReplacer("_", "", "-", "", ".", "", "[", "", "]", "").Replace(lower)
	switch compact {
	case "accesstoken", "refreshtoken", "idtoken", "authtoken", "sessiontoken",
		"apikey", "clientkey", "clientsecret", "signingkey":
		return true
	default:
		return false
	}
}

// RedactRawQuery preserves query parameter names for diagnostics but replaces
// every value. A key allowlist is not sufficient at a logging boundary because
// ordinary-looking fields such as title, body, and content can contain private
// user data. Malformed queries are redacted in full because partially parsing
// them could leak the unparsed suffix.
func RedactRawQuery(raw string) string {
	if raw == "" {
		return ""
	}
	values, err := url.ParseQuery(raw)
	if err != nil {
		return redactedValue
	}
	for key := range values {
		values[key] = []string{redactedValue}
	}
	return values.Encode()
}

// RedactURL sanitizes every query value and URL userinfo while retaining only
// the scheme, host, path, fragment, and parameter names. Invalid URLs are
// redacted in full.
func RedactURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return redactedValue
	}
	if u.User != nil {
		u.User = url.User(redactedValue)
	}
	u.RawQuery = RedactRawQuery(u.RawQuery)
	return u.String()
}

// RedactURLQueryInText sanitizes absolute HTTP(S) URLs embedded in errors.
// net/http transport errors include the complete request URL, which otherwise
// exposes query credentials when the error is logged with zap.Error.
func RedactURLQueryInText(text string) string {
	return urlInTextRE.ReplaceAllStringFunc(text, RedactURL)
}
