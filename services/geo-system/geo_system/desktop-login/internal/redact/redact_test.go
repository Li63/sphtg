package redact

import (
	"strings"
	"testing"
)

func TestString(t *testing.T) {
	in := `Authorization: Bearer abc.def refresh_token="secret" password=hunter2`
	got := String(in)
	for _, secret := range []string{"abc.def", "secret", "hunter2"} {
		if strings.Contains(got, secret) {
			t.Fatalf("redaction leaked %q in %q", secret, got)
		}
	}
}
