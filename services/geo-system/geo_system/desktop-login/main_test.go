package main

import "testing"

func TestDesktopApplicationUsesSingleInstanceLock(t *testing.T) {
	app := &App{}
	opts := desktopApplicationOptions(app)
	if opts.SingleInstanceLock == nil {
		t.Fatal("desktop application must reject a second local process")
	}
	if opts.SingleInstanceLock.UniqueId != desktopSingleInstanceID || desktopSingleInstanceID == "" {
		t.Fatalf("unexpected single-instance identity: %q", opts.SingleInstanceLock.UniqueId)
	}
	if opts.SingleInstanceLock.OnSecondInstanceLaunch == nil {
		t.Fatal("second launch must focus the existing desktop window")
	}
}
