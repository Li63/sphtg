//go:build darwin && desktopacceptance

package securestore

import "testing"

func TestAcceptanceKeychainUsesIsolatedNamespace(t *testing.T) {
	if darwinKeychainService == "com.geo.mediamatrix.securestore.v1" {
		t.Fatal("acceptance app shares the production device session")
	}
}
