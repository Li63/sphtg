package prober

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"testing"

	"github.com/yuanxujie/geo-system/internal/infra/pybrowser"
)

func TestPersistDebugBundleTightensExistingPermissions(t *testing.T) {
	root := t.TempDir()
	shot := filepath.Join(root, "metric-screenshots", "42", "doubao-7.png")
	debugDir := filepath.Join(root, "metric_debug", "42")
	debugFile := filepath.Join(debugDir, "7-debug.zip")
	if err := os.MkdirAll(debugDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(root, "metric_debug"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(debugDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(debugFile, []byte("old-sensitive-data"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(debugFile, 0o644); err != nil {
		t.Fatal(err)
	}

	payload := []byte("zip-with-cookie-and-storage")
	apiErr := &pybrowser.APIError{DebugBundleZipB64: base64.StdEncoding.EncodeToString(payload)}
	(&pyEngine{code: "doubao"}).persistDebugBundle(apiErr, AskInput{ScreenshotPath: shot, QueryID: 7})

	for _, dir := range []string{filepath.Join(root, "metric_debug"), debugDir} {
		info, statErr := os.Stat(dir)
		if statErr != nil {
			t.Fatal(statErr)
		}
		if got := info.Mode().Perm(); got != 0o700 {
			t.Errorf("directory %s mode=%#o, want 0700", dir, got)
		}
	}
	info, err := os.Stat(debugFile)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0o600 {
		t.Fatalf("debug bundle mode=%#o, want 0600", got)
	}
	got, err := os.ReadFile(debugFile)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(payload) {
		t.Fatalf("debug bundle content=%q, want replacement payload", got)
	}
}
