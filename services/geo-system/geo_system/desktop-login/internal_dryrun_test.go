//go:build !desktopdev && !desktopacceptance

package main

import "testing"

func TestInternalDesktopDryRunIsUnavailableInProductionBuild(t *testing.T) {
	app := &App{}
	if app.InternalCapabilities().DesktopDryRun {
		t.Fatal("production build exposed internal desktop dry-run")
	}
	if !app.InternalCapabilities().QueuePublishing {
		t.Fatal("production build disabled regular publishing queue")
	}
	if _, err := app.RunInternalDesktopDryRun(AccountInput{Kind: "selfmedia", AccountID: 8}); err == nil {
		t.Fatal("production build accepted internal desktop dry-run")
	}
}
