package desktoplogin

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"testing"
	"time"
)

type memoryNonceStore struct {
	seen map[string]bool
}

func (m *memoryNonceStore) UseNonce(_ context.Context, deviceID, nonce string, _ time.Duration) (bool, error) {
	key := deviceID + ":" + nonce
	if m.seen[key] {
		return false, nil
	}
	m.seen[key] = true
	return true, nil
}

func TestTokenHashMatches(t *testing.T) {
	token := "test-access-token"
	if !TokenHashMatches(HashToken(token), token) {
		t.Fatal("issued token must match its hash")
	}
	if TokenHashMatches(HashToken(token), token+"-tampered") {
		t.Fatal("tampered token matched")
	}
}

func TestVerifyRequestSignatureAndReplay(t *testing.T) {
	publicKey, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1_800_000_000, 0)
	proof := RequestProof{
		Method: "post", RequestURI: "/api/v1/desktop/login-sessions?x=1",
		Body: []byte(`{"kind":"metric"}`), Timestamp: now.Unix(),
		Nonce: "0123456789abcdef", AccessToken: "secret-access-token",
	}
	proof.Signature, err = SignRequest(privateKey, proof)
	if err != nil {
		t.Fatal(err)
	}
	nonces := &memoryNonceStore{seen: map[string]bool{}}
	if err := VerifyRequest(context.Background(), publicKey, "device-1", proof, now, nonces); err != nil {
		t.Fatalf("valid proof rejected: %v", err)
	}
	if err := VerifyRequest(context.Background(), publicKey, "device-1", proof, now, nonces); !errors.Is(err, ErrRequestReplay) {
		t.Fatalf("replay error=%v, want ErrRequestReplay", err)
	}

	proof.Nonce = "fedcba9876543210"
	proof.Body = []byte(`{"kind":"selfmedia"}`)
	if err := VerifyRequest(context.Background(), publicKey, "device-1", proof, now, &memoryNonceStore{seen: map[string]bool{}}); !errors.Is(err, ErrRequestSignature) {
		t.Fatalf("tampered body error=%v, want ErrRequestSignature", err)
	}
}

func TestVerifyRequestTimestamp(t *testing.T) {
	publicKey, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1_800_000_000, 0)
	proof := RequestProof{Method: "GET", RequestURI: "/api/v1/desktop/accounts", Timestamp: now.Add(-6 * time.Minute).Unix(), Nonce: "0123456789abcdef", AccessToken: "token"}
	proof.Signature, err = SignRequest(privateKey, proof)
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyRequest(context.Background(), publicKey, "device-1", proof, now, &memoryNonceStore{seen: map[string]bool{}}); !errors.Is(err, ErrRequestTimestamp) {
		t.Fatalf("timestamp error=%v, want ErrRequestTimestamp", err)
	}
}
