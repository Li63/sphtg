package identity

import (
	"crypto"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"

	"github.com/yuanxujie/geo-system/desktop-login/internal/securestore"
)

const privateKeyName = "device-ed25519-private"

type Identity struct {
	private ed25519.PrivateKey
}

func LoadOrCreate(store securestore.Store) (*Identity, error) {
	stored, err := store.Get(privateKeyName)
	switch {
	case err == nil:
		if len(stored) != ed25519.PrivateKeySize {
			return nil, errors.New("stored device private key has invalid length")
		}
		return &Identity{private: ed25519.PrivateKey(append([]byte(nil), stored...))}, nil
	case !errors.Is(err, securestore.ErrNotFound):
		return nil, err
	}
	_, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("generate device identity: %w", err)
	}
	if err := store.Put(privateKeyName, privateKey); err != nil {
		return nil, fmt.Errorf("store device identity: %w", err)
	}
	return &Identity{private: privateKey}, nil
}

func (i *Identity) PublicKeyBase64() string {
	if i == nil || len(i.private) != ed25519.PrivateKeySize {
		return ""
	}
	return base64.RawURLEncoding.EncodeToString(i.private.Public().(ed25519.PublicKey))
}

// Signer returns an in-memory copy of the device key for request proof signing.
// The original key remains owned by the DPAPI-backed identity store.
func (i *Identity) Signer() crypto.Signer {
	if i == nil || len(i.private) != ed25519.PrivateKeySize {
		return nil
	}
	return ed25519.PrivateKey(append([]byte(nil), i.private...))
}

func (i *Identity) Sign(message []byte) string {
	if i == nil || len(i.private) != ed25519.PrivateKeySize {
		return ""
	}
	return base64.RawURLEncoding.EncodeToString(ed25519.Sign(i.private, message))
}
