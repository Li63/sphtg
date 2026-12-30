package logredact

import (
	"strings"
	"testing"
)

func TestRedactRawQueryRedactsEveryValue(t *testing.T) {
	raw := "page=2&sort=created_at&title=title-canary&body=body-canary&content=content-canary&token=one&token=two&access_token=a&api_key=b&key=c&client_secret=d&signature=e&auth=f&authToken=g"
	got := RedactRawQuery(raw)
	for _, secret := range []string{"2", "created_at", "title-canary", "body-canary", "content-canary", "one", "two", "access_token=a", "api_key=b", "key=c", "client_secret=d", "signature=e", "auth=f", "authToken=g"} {
		if strings.Contains(got, secret) {
			t.Fatalf("redacted query leaked %q: %s", secret, got)
		}
	}
	for _, key := range []string{"page=", "sort=", "title=", "body=", "content="} {
		if !strings.Contains(got, key+redactedValue) {
			t.Fatalf("redacted parameter %q missing: %s", key, got)
		}
	}
	if count := strings.Count(got, redactedValue); count != 13 {
		t.Fatalf("redaction count=%d, want 13: %s", count, got)
	}
}

func TestRedactRawQueryFailsClosedOnMalformedInput(t *testing.T) {
	if got := RedactRawQuery("page=2&token=%zzsecret"); got != redactedValue {
		t.Fatalf("malformed query=%q, want %q", got, redactedValue)
	}
}

func TestRedactURLQueryInText(t *testing.T) {
	input := `Get "https://user:pass@api.example.test/items?page=3&token=secret-token&apiKey=secret-key": dial tcp failed`
	got := RedactURLQueryInText(input)
	for _, secret := range []string{"user", "pass", "secret-token", "secret-key"} {
		if strings.Contains(got, secret) {
			t.Fatalf("URL error leaked %q: %s", secret, got)
		}
	}
	if strings.Contains(got, "page=3") || !strings.Contains(got, "page=REDACTED") || !strings.Contains(got, "api.example.test/items") {
		t.Fatalf("diagnostic URL fields missing: %s", got)
	}
}

func TestSensitiveQueryKeyDoesNotMatchUnrelatedWords(t *testing.T) {
	for _, key := range []string{"monkey", "hockey", "authentication_mode", "sort"} {
		if IsSensitiveQueryKey(key) {
			t.Fatalf("ordinary key %q classified sensitive", key)
		}
	}
}
