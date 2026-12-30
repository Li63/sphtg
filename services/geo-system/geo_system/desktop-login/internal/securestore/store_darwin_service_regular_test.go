//go:build darwin && !desktopacceptance

package securestore

import "testing"

func TestProductionKeychainKeepsExistingNamespace(t *testing.T) {
	if darwinKeychainService != "com.geo.mediamatrix.securestore.v1" {
		t.Fatal("production keychain namespace changed")
	}
}
