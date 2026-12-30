package pybrowser

import (
	"os"
	"path/filepath"
	"testing"
)

func TestExecutableDigestUsesFileContent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "executor")
	if err := os.WriteFile(path, []byte("first"), 0o600); err != nil {
		t.Fatal(err)
	}
	first, err := executableDigest(path)
	if err != nil || len(first) != 64 {
		t.Fatalf("first digest: %q, %v", first, err)
	}
	if err := os.WriteFile(path, []byte("second"), 0o600); err != nil {
		t.Fatal(err)
	}
	second, err := executableDigest(path)
	if err != nil || second == first {
		t.Fatalf("second digest did not change: %q, %v", second, err)
	}
	if got := (&Supervisor{}).RunningExecutableSHA256(); got != "" {
		t.Fatalf("stopped supervisor advertised revision: %q", got)
	}
}
