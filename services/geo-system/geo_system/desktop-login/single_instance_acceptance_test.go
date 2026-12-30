//go:build desktopacceptance

package main

import "testing"

func TestAcceptanceAppUsesSeparateSingleInstanceLock(t *testing.T) {
	if desktopSingleInstanceID == "d36bce9f-b58b-4c57-9c20-66df44c7a184" {
		t.Fatal("acceptance app must not share the production single-instance lock")
	}
}
