//go:build bindings

package main

import "github.com/yuanxujie/geo-system/desktop-login/internal/securestore"

// Wails executes a temporary `wailsbindings` binary while generating the
// frontend contract. That process only reflects method signatures and must
// never query a developer's real Keychain/DPAPI store or create device keys.
func newAppSecureStore() (securestore.Store, error) {
	return securestore.NewEphemeralForTesting(), nil
}
