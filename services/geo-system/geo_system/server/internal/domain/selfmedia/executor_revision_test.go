package selfmedia

import (
	"strings"
	"testing"
)

func TestCombinedExecutorRevisionBindsBothRunningBinaries(t *testing.T) {
	goDigest := strings.Repeat("a", 64)
	pythonDigest := strings.Repeat("b", 64)
	got := combinedExecutorRevision(goDigest, pythonDigest)
	if got != "g"+strings.Repeat("a", 16)+"p"+strings.Repeat("b", 16) {
		t.Fatalf("unexpected revision: %q", got)
	}
	if len(got) > 40 {
		t.Fatalf("revision exceeds database column: %d", len(got))
	}
	if other := combinedExecutorRevision(goDigest, strings.Repeat("c", 64)); other == got {
		t.Fatal("changing Python executable must change record revision")
	}
	for _, bad := range []string{"", "unknown", strings.Repeat("g", 64)} {
		if got := combinedExecutorRevision(goDigest, bad); got != "" {
			t.Fatalf("invalid Python digest produced revision: %q", got)
		}
	}
}
