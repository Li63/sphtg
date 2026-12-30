package browser

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

const (
	ChromeName        = "Google Chrome"
	ChromeDownloadURL = "https://www.google.com/chrome/"
	overrideEnv       = "GEO_DESKTOP_CHROME_PATH"
)

// Status is the result of locating a supported system browser. ExecutablePath
// is intentionally kept internal to the desktop process and is never exposed
// to the frontend.
type Status struct {
	Available      bool
	BrowserName    string
	ExecutablePath string
}

// Detect locates Google Chrome Stable in the supported platform locations.
// The explicit override exists for development and automated tests.
func Detect() Status {
	return detect(runtime.GOOS, os.LookupEnv, regularFile)
}

type lookupEnvFunc func(string) (string, bool)
type isFileFunc func(string) bool

func detect(goos string, lookupEnv lookupEnvFunc, isFile isFileFunc) Status {
	if configured, ok := lookupEnv(overrideEnv); ok {
		if path := strings.TrimSpace(configured); path != "" && isFile(path) {
			return available(path)
		}
	}
	for _, candidate := range standardCandidates(goos, lookupEnv) {
		if isFile(candidate) {
			return available(candidate)
		}
	}
	return Status{BrowserName: ChromeName}
}

func standardCandidates(goos string, lookupEnv lookupEnvFunc) []string {
	switch goos {
	case "windows":
		return windowsCandidates(lookupEnv)
	case "darwin":
		return darwinCandidates(lookupEnv)
	default:
		return nil
	}
}

func windowsCandidates(lookupEnv lookupEnvFunc) []string {
	locations := []struct {
		environment string
		relative    []string
	}{
		{"LOCALAPPDATA", []string{"Google", "Chrome", "Application", "chrome.exe"}},
		{"ProgramFiles", []string{"Google", "Chrome", "Application", "chrome.exe"}},
		{"ProgramFiles(x86)", []string{"Google", "Chrome", "Application", "chrome.exe"}},
	}
	candidates := make([]string, 0, len(locations))
	for _, location := range locations {
		root, ok := lookupEnv(location.environment)
		root = strings.TrimSpace(root)
		if !ok || root == "" {
			continue
		}
		parts := append([]string{root}, location.relative...)
		candidates = append(candidates, filepath.Join(parts...))
	}
	return candidates
}

func darwinCandidates(lookupEnv lookupEnvFunc) []string {
	candidates := []string{
		filepath.Join(string(filepath.Separator), "Applications", "Google Chrome.app", "Contents", "MacOS", "Google Chrome"),
	}
	if home, ok := lookupEnv("HOME"); ok {
		if home = strings.TrimSpace(home); home != "" {
			candidates = append(candidates, filepath.Join(home, "Applications", "Google Chrome.app", "Contents", "MacOS", "Google Chrome"))
		}
	}
	return candidates
}

func regularFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

func available(path string) Status {
	return Status{Available: true, BrowserName: ChromeName, ExecutablePath: filepath.Clean(path)}
}
