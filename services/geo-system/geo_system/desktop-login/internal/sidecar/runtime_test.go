package sidecar

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestConfigureRuntimeUsesDetectedSystemChrome(t *testing.T) {
	t.Setenv("GEO_PYBROWSER_CHROMIUM_PATH", "C:\\stale\\chrome.exe")
	t.Setenv("PYTHONUTF8", "0")
	t.Setenv("PYTHONIOENCODING", "gbk")
	chromiumPath := filepath.Join(t.TempDir(), "Google", "Chrome", "Application", "chrome.exe")
	command := exec.Command("ignored")
	configureRuntime(command, chromiumPath)
	want := "GEO_PYBROWSER_CHROMIUM_PATH=" + chromiumPath
	found := false
	utf8 := false
	ioEncoding := false
	for _, value := range command.Env {
		if value == want {
			found = true
		}
		if strings.HasPrefix(value, "GEO_PYBROWSER_CHROMIUM_PATH=") && value != want {
			t.Fatalf("unexpected chromium environment: %q", value)
		}
		utf8 = utf8 || value == "PYTHONUTF8=1"
		ioEncoding = ioEncoding || value == "PYTHONIOENCODING=utf-8"
	}
	if !found {
		t.Fatalf("missing %q in %#v", want, command.Env)
	}
	if !utf8 || !ioEncoding {
		t.Fatalf("missing forced UTF-8 environment in %#v", command.Env)
	}
}

func TestConfigureRuntimeWithoutDetectedChromeStillForcesUTF8(t *testing.T) {
	command := exec.Command("ignored")
	configureRuntime(command, "")
	joined := strings.Join(command.Env, "\n")
	if !strings.Contains(joined, "PYTHONUTF8=1") || !strings.Contains(joined, "PYTHONIOENCODING=utf-8") {
		t.Fatalf("missing forced UTF-8 environment in %#v", command.Env)
	}
	if strings.Contains(joined, "GEO_PYBROWSER_CHROMIUM_PATH=") {
		t.Fatalf("empty browser path should not set a browser override, got %#v", command.Env)
	}
}

func TestSetBrowserPathRejectsEmptyPath(t *testing.T) {
	client := New("ignored", nil)
	if err := client.SetBrowserPath("  "); err == nil {
		t.Fatal("empty browser path accepted")
	}
	if err := client.SetBrowserPath(`C:\\Program Files\\Google\\Chrome\\Application\\chrome.exe`); err != nil {
		t.Fatalf("valid browser path rejected: %v", err)
	}
}
