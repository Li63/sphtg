//go:build !windows

package identity

import (
	"testing"

	"github.com/yuanxujie/geo-system/desktop-login/internal/securestore"
)

func TestLoadOrCreateStableWithinStore(t *testing.T) {
	store := securestore.NewEphemeralForTesting()
	first, err := LoadOrCreate(store)
	if err != nil {
		t.Fatal(err)
	}
	second, err := LoadOrCreate(store)
	if err != nil {
		t.Fatal(err)
	}
	if first.PublicKeyBase64() == "" || first.PublicKeyBase64() != second.PublicKeyBase64() {
		t.Fatal("device identity was not stable")
	}
	if first.Sign([]byte("message")) == "" {
		t.Fatal("signature is empty")
	}
}
