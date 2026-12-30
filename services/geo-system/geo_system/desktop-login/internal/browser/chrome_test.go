package browser

import (
	"path/filepath"
	"testing"
)

func TestDetectWindowsChromeLocationsInPriorityOrder(t *testing.T) {
	environment := map[string]string{
		"LOCALAPPDATA":      `C:\Users\tester\AppData\Local`,
		"ProgramFiles":      `C:\Program Files`,
		"ProgramFiles(x86)": `C:\Program Files (x86)`,
	}
	lookup := func(key string) (string, bool) {
		value, ok := environment[key]
		return value, ok
	}
	want := filepath.Join(environment["LOCALAPPDATA"], "Google", "Chrome", "Application", "chrome.exe")
	status := detect("windows", lookup, func(path string) bool { return path == want })
	if !status.Available || status.ExecutablePath != want || status.BrowserName != ChromeName {
		t.Fatalf("unexpected status: %+v", status)
	}

	programFiles := filepath.Join(environment["ProgramFiles"], "Google", "Chrome", "Application", "chrome.exe")
	checked := make([]string, 0, 2)
	status = detect("windows", lookup, func(path string) bool {
		checked = append(checked, path)
		return path == programFiles
	})
	if !status.Available || status.ExecutablePath != programFiles {
		t.Fatalf("program files Chrome not found: %+v", status)
	}
	if len(checked) != 2 || checked[0] != want || checked[1] != programFiles {
		t.Fatalf("unexpected search order: %#v", checked)
	}
}

func TestDetectUsesExplicitDevelopmentOverride(t *testing.T) {
	want := filepath.Join(t.TempDir(), "chrome.exe")
	lookup := func(key string) (string, bool) {
		if key == overrideEnv {
			return want, true
		}
		return "", false
	}
	status := detect("darwin", lookup, func(path string) bool { return path == want })
	if !status.Available || status.ExecutablePath != want {
		t.Fatalf("override was not used: %+v", status)
	}
}

func TestDetectDarwinChromeLocationsInPriorityOrder(t *testing.T) {
	systemChrome := filepath.Join(string(filepath.Separator), "Applications", "Google Chrome.app", "Contents", "MacOS", "Google Chrome")
	userChrome := filepath.Join(string(filepath.Separator), "Users", "tester", "Applications", "Google Chrome.app", "Contents", "MacOS", "Google Chrome")
	lookup := func(key string) (string, bool) {
		if key == "HOME" {
			return filepath.Join(string(filepath.Separator), "Users", "tester"), true
		}
		return "", false
	}

	checked := make([]string, 0, 2)
	status := detect("darwin", lookup, func(path string) bool {
		checked = append(checked, path)
		return path == userChrome
	})
	if !status.Available || status.ExecutablePath != userChrome || status.BrowserName != ChromeName {
		t.Fatalf("user Chrome not found: %+v", status)
	}
	if len(checked) != 2 || checked[0] != systemChrome || checked[1] != userChrome {
		t.Fatalf("unexpected search order: %#v", checked)
	}

	status = detect("darwin", lookup, func(path string) bool { return path == systemChrome })
	if !status.Available || status.ExecutablePath != systemChrome {
		t.Fatalf("system Chrome not found: %+v", status)
	}
}

func TestDetectUnsupportedPlatformDoesNotGuessBrowserLocation(t *testing.T) {
	status := detect("linux", func(string) (string, bool) { return "", false }, func(string) bool {
		t.Fatal("unsupported platform detection should not probe filesystem without an override")
		return false
	})
	if status.Available || status.BrowserName != ChromeName || status.ExecutablePath != "" {
		t.Fatalf("unexpected non-Windows status: %+v", status)
	}
}

func TestDetectRejectsMissingOverrideAndFallsBack(t *testing.T) {
	lookup := func(key string) (string, bool) {
		switch key {
		case overrideEnv:
			return `C:\missing\chrome.exe`, true
		case "ProgramFiles(x86)":
			return `C:\Program Files (x86)`, true
		default:
			return "", false
		}
	}
	want := filepath.Join(`C:\Program Files (x86)`, "Google", "Chrome", "Application", "chrome.exe")
	status := detect("windows", lookup, func(path string) bool { return path == want })
	if !status.Available || status.ExecutablePath != want {
		t.Fatalf("standard location fallback failed: %+v", status)
	}
}
