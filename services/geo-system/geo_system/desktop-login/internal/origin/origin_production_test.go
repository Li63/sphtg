//go:build !desktopdev

package origin

import "testing"

func TestParseRejectsLoopbackHTTPInProductionBuild(t *testing.T) {
	for _, value := range []string{"http://localhost:8200", "http://127.0.0.1:8200", "http://[::1]:8200"} {
		if parsed, err := Parse(value); err == nil {
			t.Fatalf("Parse(%q) unexpectedly succeeded: %s", value, parsed)
		}
	}
}
