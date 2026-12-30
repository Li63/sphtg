//go:build desktopdev

package origin

import "testing"

func TestParseAllowsLoopbackHTTPInDesktopDevBuild(t *testing.T) {
	for _, value := range []string{"http://localhost:8200", "http://127.0.0.1:8200", "http://[::1]:8200"} {
		if _, err := Parse(value); err != nil {
			t.Fatalf("Parse(%q): %v", value, err)
		}
	}
}
