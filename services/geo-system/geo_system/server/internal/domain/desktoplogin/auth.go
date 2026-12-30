package desktoplogin

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"
)

const (
	tokenBytes       = 32
	requestProofSkew = 5 * time.Minute
	nonceTTL         = 10 * time.Minute
)

var (
	ErrInvalidToken       = errors.New("desktop login: invalid token")
	ErrDeviceRevoked      = errors.New("desktop login: device revoked")
	ErrRequestSignature   = errors.New("desktop login: invalid request signature")
	ErrRequestReplay      = errors.New("desktop login: request replayed")
	ErrRequestTimestamp   = errors.New("desktop login: request timestamp outside allowed window")
	ErrInvalidPublicKey   = errors.New("desktop login: invalid Ed25519 public key")
	ErrInvalidDeviceInput = errors.New("desktop login: invalid device input")
)

type TokenPair struct {
	AccessToken      string    `json:"access_token"`
	AccessExpiresAt  time.Time `json:"access_expires_at"`
	RefreshToken     string    `json:"refresh_token"`
	RefreshExpiresAt time.Time `json:"refresh_expires_at"`
}

func generateToken(r io.Reader) (string, error) {
	if r == nil {
		r = rand.Reader
	}
	raw := make([]byte, tokenBytes)
	if _, err := io.ReadFull(r, raw); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}

func HashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func TokenHashMatches(hash, token string) bool {
	want, err := hex.DecodeString(hash)
	if err != nil || len(want) != sha256.Size {
		return false
	}
	got := sha256.Sum256([]byte(token))
	return subtle.ConstantTimeCompare(want, got[:]) == 1
}

type RequestProof struct {
	Method      string
	RequestURI  string
	Body        []byte
	Timestamp   int64
	Nonce       string
	AccessToken string
	Signature   string
}

// NonceStore must atomically consume a nonce. It returns false when the same
// device/nonce has already been seen. Redis SET NX with ttl is the intended
// production implementation.
type NonceStore interface {
	UseNonce(ctx context.Context, deviceID, nonce string, ttl time.Duration) (bool, error)
}

func canonicalRequest(proof RequestProof) []byte {
	bodySum := sha256.Sum256(proof.Body)
	parts := []string{
		"geo-desktop-request-v1",
		strings.ToUpper(strings.TrimSpace(proof.Method)),
		proof.RequestURI,
		hex.EncodeToString(bodySum[:]),
		strconv.FormatInt(proof.Timestamp, 10),
		proof.Nonce,
		HashToken(proof.AccessToken),
	}
	return []byte(strings.Join(parts, "\n"))
}

func SignRequest(privateKey ed25519.PrivateKey, proof RequestProof) (string, error) {
	if len(privateKey) != ed25519.PrivateKeySize {
		return "", ErrInvalidPublicKey
	}
	sig := ed25519.Sign(privateKey, canonicalRequest(proof))
	return base64.RawURLEncoding.EncodeToString(sig), nil
}

func decodeSignature(v string) ([]byte, error) {
	v = strings.TrimSpace(v)
	if raw, err := base64.RawURLEncoding.DecodeString(v); err == nil {
		return raw, nil
	}
	return base64.StdEncoding.DecodeString(v)
}

// VerifyRequest proves possession of the device private key and consumes the
// nonce after cryptographic verification. Access-token validity is checked by
// Service.AuthenticateAccess before this function is called.
func VerifyRequest(ctx context.Context, publicKey []byte, deviceID string, proof RequestProof, now time.Time, nonces NonceStore) error {
	if len(publicKey) != ed25519.PublicKeySize {
		return ErrInvalidPublicKey
	}
	if len(proof.Nonce) < 16 || len(proof.Nonce) > 128 || strings.ContainsAny(proof.Nonce, "\r\n") {
		return ErrRequestSignature
	}
	requestTime := time.Unix(proof.Timestamp, 0)
	if requestTime.Before(now.Add(-requestProofSkew)) || requestTime.After(now.Add(requestProofSkew)) {
		return ErrRequestTimestamp
	}
	sig, err := decodeSignature(proof.Signature)
	if err != nil || len(sig) != ed25519.SignatureSize ||
		!ed25519.Verify(ed25519.PublicKey(publicKey), canonicalRequest(proof), sig) {
		return ErrRequestSignature
	}
	if nonces == nil {
		return errors.New("desktop login: nonce store required")
	}
	used, err := nonces.UseNonce(ctx, deviceID, proof.Nonce, nonceTTL)
	if err != nil {
		return fmt.Errorf("consume request nonce: %w", err)
	}
	if !used {
		return ErrRequestReplay
	}
	return nil
}
