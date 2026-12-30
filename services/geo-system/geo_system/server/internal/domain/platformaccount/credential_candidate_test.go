package platformaccount

import (
	"bytes"
	"errors"
	"testing"

	"github.com/yuanxujie/geo-system/internal/pkg/crypto"
)

func TestHashPlatformSubjectIsScopedByPlatform(t *testing.T) {
	a := HashPlatformSubject("doubao", "user-123")
	b := HashPlatformSubject("deepseek", "user-123")
	if a == "" || len(a) != 64 {
		t.Fatalf("unexpected subject hash %q", a)
	}
	if a == b {
		t.Fatal("same external subject on different platforms must not share a hash")
	}
	if got := HashPlatformSubject(" DOUBAO ", "user-123"); got != a {
		t.Fatalf("platform code normalization mismatch: %q != %q", got, a)
	}
	if got := HashPlatformSubject("doubao", "   "); got != "" {
		t.Fatalf("empty subject should stay empty, got %q", got)
	}
}

func TestResolveSubjectBinding(t *testing.T) {
	if value, changed, err := resolveSubjectBinding("", "subject-a", false, false); err != nil || !changed || value != "subject-a" {
		t.Fatalf("initial subject binding failed: value=%q changed=%v err=%v", value, changed, err)
	}
	if _, changed, err := resolveSubjectBinding("subject-a", "subject-a", false, false); err != nil || changed {
		t.Fatalf("matching subject should be retained: changed=%v err=%v", changed, err)
	}
	if _, _, err := resolveSubjectBinding("subject-a", "subject-b", false, false); !errors.Is(err, ErrPlatformSubjectMismatch) {
		t.Fatalf("mismatched desktop subject must be rejected: %v", err)
	}
	if _, _, err := resolveSubjectBinding("subject-a", "", false, false); !errors.Is(err, ErrPlatformSubjectMismatch) {
		t.Fatalf("missing desktop subject must not bypass an existing binding: %v", err)
	}
	if value, changed, err := resolveSubjectBinding("subject-a", "", true, false); err != nil || !changed || value != "" {
		t.Fatalf("cloud fallback should clear unverifiable binding: value=%q changed=%v err=%v", value, changed, err)
	}
}

func TestResolveSubjectBindingPublicPoolFailsClosed(t *testing.T) {
	for _, candidate := range []string{"", "subject-a"} {
		if _, _, err := resolveSubjectBinding("", candidate, false, true); !errors.Is(err, ErrPlatformSubjectMismatch) {
			t.Fatalf("unbound public account accepted candidate %q: %v", candidate, err)
		}
	}
	for _, candidate := range []string{"", "subject-b"} {
		if _, _, err := resolveSubjectBinding("subject-a", candidate, false, true); !errors.Is(err, ErrPlatformSubjectMismatch) {
			t.Fatalf("public account accepted candidate %q against bound identity: %v", candidate, err)
		}
	}
	if value, changed, err := resolveSubjectBinding("subject-a", "subject-a", false, true); err != nil || changed || value != "subject-a" {
		t.Fatalf("matching public identity rejected: value=%q changed=%v err=%v", value, changed, err)
	}
}

func TestCredentialAADPreventsCrossAccountDecrypt(t *testing.T) {
	cipher, err := crypto.New("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	plain := []byte(`{"schema_version":2}`)
	cipherText, err := cipher.EncryptWithAAD(plain, credentialAAD(7, 11, "doubao", 3))
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := cipher.DecryptWithAAD(cipherText, credentialAAD(7, 11, "doubao", 3))
	if err != nil || !bytes.Equal(decoded, plain) {
		t.Fatalf("matching AAD failed: decoded=%q err=%v", decoded, err)
	}
	if _, err := cipher.DecryptWithAAD(cipherText, credentialAAD(7, 12, "doubao", 3)); err == nil {
		t.Fatal("cross-account AAD unexpectedly decrypted")
	}
	if _, err := cipher.DecryptWithAAD(cipherText, credentialAAD(7, 11, "doubao", 2)); err == nil {
		t.Fatal("stale credential version unexpectedly decrypted")
	}
}
